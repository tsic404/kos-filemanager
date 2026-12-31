// Command kos-filemanager-dataplane runs the file manager's own service as an
// independent process (KOSD-NG-10). It holds its own cluster credentials; the
// console BFF never does (KOSD-C-12).
//
// The process reads its deployment inputs from the environment and refuses to
// start when one is missing, so a half-wired deployment fails loudly instead of
// serving without an authorization input.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/tsic404/kos-filemanager/pkg/dataplane"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "kos-filemanager-dataplane:", err)
		os.Exit(1)
	}
}

// run wires the process to its real inputs: the environment, the standalone
// service that resolves the cluster credentials, the host's listen call, and the
// interrupt or termination signal that ends it.
func run() error {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	return serve(ctx, os.Getenv, standaloneHandler, (*http.Server).ListenAndServe)
}

// standaloneHandler assembles the data plane the process serves.
func standaloneHandler(deployment dataplane.Deployment) (http.Handler, error) {
	service, err := dataplane.NewStandalone(deployment)
	if err != nil {
		return nil, err
	}
	return service.Handler(), nil
}

// serve is the process's one decision path. Each outside input is a parameter,
// so a unit case can drive every refusal and the shutdown without a cluster, a
// bound port or a signal to its own process; the real binding and signal
// handling are exercised by the integration process case.
func serve(ctx context.Context, getenv func(string) string,
	build func(dataplane.Deployment) (http.Handler, error),
	listen func(*http.Server) error) error {
	deployment, err := dataplane.FromEnvironment(getenv)
	if err != nil {
		return err
	}
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	deployment.Log = log
	handler, err := build(deployment)
	if err != nil {
		return err
	}
	server := &http.Server{
		Addr:              deployment.Addr,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       2 * time.Minute,
	}
	servers := []*http.Server{server}
	// The readiness endpoint is served only on the private asset-status port;
	// the public Service keeps routing to the http port alone (KOSD-C-130).
	if provider, ok := handler.(interface{ StatusHandler() http.Handler }); ok && deployment.AssetStatusAddr != "" {
		servers = append(servers, &http.Server{
			Addr:              deployment.AssetStatusAddr,
			Handler:           provider.StatusHandler(),
			ReadHeaderTimeout: 10 * time.Second,
			IdleTimeout:       2 * time.Minute,
		})
	}
	answered := make(chan error, len(servers))
	for _, candidate := range servers {
		go func(target *http.Server) { answered <- listen(target) }(candidate)
	}
	log.Info("data plane listens", "address", deployment.Addr,
		"assetStatusAddress", deployment.AssetStatusAddr, "volumeRoot", deployment.VolumeRoot)
	for range servers {
		select {
		case err := <-answered:
			if !errors.Is(err, http.ErrServerClosed) {
				return err
			}
		case <-ctx.Done():
			shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			for _, candidate := range servers {
				if err := candidate.Shutdown(shutdown); err != nil {
					cancel()
					return fmt.Errorf("shut down: %w", err)
				}
			}
			cancel()
			return nil
		}
	}
	return nil
}

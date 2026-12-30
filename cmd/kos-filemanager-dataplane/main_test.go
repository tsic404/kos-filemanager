package main

// The cases below drive the standalone process's decision path with the outside
// inputs as parameters: the deployment inputs it insists on, the failures it
// reports, and the shutdown a cancelled context asks for (KOSD-C-12,
// KOSD-C-73). A real port and a real SIGTERM are the integration process case's
// job, so none of these cases opens a socket, signals this process or reads the
// host's credentials. Every wait has a deadline, and no stand-in calls t.Fatal
// from serve's goroutine: an unexpected listener call is reported to the test
// goroutine instead, so a regression fails the case instead of hanging it.

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/tsic404/kos-filemanager/pkg/dataplane"
)

// serveWithin runs one serve call on its own goroutine and fails the case when
// it does not return inside the deadline.
func serveWithin(t *testing.T, within time.Duration, call func() error) error {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- call() }()
	select {
	case err := <-done:
		return err
	case <-time.After(within):
		t.Fatalf("serve did not return within %s", within)
		return nil
	}
}

// deploymentInputs answers the four deployment inputs from one map, so a case
// states exactly what the process would read.
func deploymentInputs(values map[string]string) func(string) string {
	return func(name string) string { return values[name] }
}

// servingInputs are the inputs a case that is not about the startup refusals
// injects.
func servingInputs() map[string]string {
	return map[string]string{
		dataplane.EnvAddr:                  "127.0.0.1:0",
		dataplane.EnvVolumeRoot:            "/volumes",
		dataplane.EnvWindowVerificationDir: "/window-verification",
	}
}

// handlerOf stands in for the assembled data plane, whose own cases live with
// the package.
func handlerOf(t *testing.T) func(dataplane.Deployment) (http.Handler, error) {
	t.Helper()
	return func(dataplane.Deployment) (http.Handler, error) { return http.NewServeMux(), nil }
}

// listenerSink returns a listener stand-in that reports an unexpected call to
// the test goroutine instead of failing on serve's goroutine.
func listenerSink() (func(*http.Server) error, <-chan struct{}) {
	called := make(chan struct{}, 1)
	return func(*http.Server) error {
		select {
		case called <- struct{}{}:
		default:
		}
		return errors.New("the listener ran although the case expects a refusal")
	}, called
}

// requireNoListenerCall fails when the listener ran although the case asserts a
// refusal before it.
func requireNoListenerCall(t *testing.T, called <-chan struct{}) {
	t.Helper()
	select {
	case <-called:
		t.Fatalf("serve reached the listener before the refusal it asserts")
	default:
	}
}

// TestServe__refusesToStartWithoutInjection checks that a half-wired deployment
// ends instead of serving with an authorization input left out.
func TestServe__refusesToStartWithoutInjection(t *testing.T) {
	listen, called := listenerSink()
	err := serveWithin(t, 5*time.Second, func() error {
		return serve(context.Background(), deploymentInputs(nil), handlerOf(t), listen)
	})
	if err == nil {
		t.Fatalf("serve = no error, want a refusal")
	}
	for _, name := range []string{dataplane.EnvVolumeRoot, dataplane.EnvWindowVerificationDir} {
		if !strings.Contains(err.Error(), name) {
			t.Fatalf("serve = %v, want it to name %s", err, name)
		}
	}
	requireNoListenerCall(t, called)
}

// TestServe__reportsRefusedClusterCredentials checks that a host with neither a
// kubeconfig nor a service account ends the process with the assembly's refusal
// instead of serving unauthenticated.
func TestServe__reportsRefusedClusterCredentials(t *testing.T) {
	refusal := errors.New("dataplane: refusing to start: no " + dataplane.EnvKubeconfig +
		" and no in-cluster service account: no service account token")
	build := func(dataplane.Deployment) (http.Handler, error) { return nil, refusal }
	listen, called := listenerSink()

	err := serveWithin(t, 5*time.Second, func() error {
		return serve(context.Background(), deploymentInputs(servingInputs()), build, listen)
	})
	if !errors.Is(err, refusal) {
		t.Fatalf("serve = %v, want the assembly's refusal %v", err, refusal)
	}
	requireNoListenerCall(t, called)
}

// TestServe__reportsTheListenFailure checks that an address the host will not
// bind ends the process with that failure instead of being retried on another
// port.
func TestServe__reportsTheListenFailure(t *testing.T) {
	bindFailure := errors.New("listen tcp 127.0.0.1:0: bind: address already in use")
	listen := func(*http.Server) error { return bindFailure }

	err := serveWithin(t, 5*time.Second, func() error {
		return serve(context.Background(), deploymentInputs(servingInputs()), handlerOf(t), listen)
	})
	if !errors.Is(err, bindFailure) {
		t.Fatalf("serve = %v, want the bind failure %v", err, bindFailure)
	}
}

// TestServe__stopsWhenTheContextIsCancelled checks the graceful path: a
// cancelled context shuts the server down and ends the process without an
// error.
func TestServe__stopsWhenTheContextIsCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	started := make(chan struct{})
	shutDown := make(chan struct{})
	listen := func(server *http.Server) error {
		server.RegisterOnShutdown(func() { close(shutDown) })
		close(started)
		<-shutDown
		return http.ErrServerClosed
	}

	result := make(chan error, 1)
	go func() { result <- serve(ctx, deploymentInputs(servingInputs()), handlerOf(t), listen) }()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatalf("serve never reached the listener")
	}
	cancel()

	select {
	case err := <-result:
		if err != nil {
			t.Fatalf("serve after the cancellation = %v, want a clean stop", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("serve did not stop after the cancellation")
	}
	// The server closes the shutdown hook from its own goroutine, so give it a
	// bounded moment to run rather than reading it once.
	select {
	case <-shutDown:
	case <-time.After(5 * time.Second):
		t.Fatalf("serve returned without shutting the server down")
	}
}

package dataplane

import (
	"fmt"
	"log/slog"
	"os"
	"strings"
	"time"

	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"

	"github.com/tsic404/kos-filemanager/pkg/product"
)

// Environment variables the standalone service reads. The data plane holds its
// own cluster credentials; the console BFF never does (KOSD-C-12).
const (
	// EnvAddr is the address the service listens on.
	EnvAddr = "KOS_FILEMANAGER_ADDR"
	// EnvVolumeRoot is the directory the volume mounts live under.
	EnvVolumeRoot = "KOS_FILEMANAGER_VOLUME_ROOT"
	// EnvVolumeNamespace bounds the Volume API reads; empty reads every
	// namespace, and the installed application sets its own namespace.
	EnvVolumeNamespace = "KOS_FILEMANAGER_VOLUME_NAMESPACE"
	// EnvWindowVerificationDir is the directory the installation delivers the
	// dedicated client identity, trust material and private verification
	// address into (KOSD-C-131).
	EnvWindowVerificationDir = "KOS_FILEMANAGER_WINDOW_VERIFICATION_DIR"
	// EnvEntryOrigin is the window entry's origin; empty uses the product's
	// declared default.
	EnvEntryOrigin = "KOS_FILEMANAGER_ENTRY_ORIGIN"
	// EnvKubeconfig is the cluster credentials file; empty means in-cluster.
	EnvKubeconfig = "KOS_FILEMANAGER_KUBECONFIG"
	// EnvAssetStatusAddr is the private readiness port the splitter listens on;
	// it is never exposed through the Service or Ingress (KOSD-C-130).
	EnvAssetStatusAddr = "KOS_FILEMANAGER_ASSET_STATUS_ADDR"
	// DefaultAddr is the listen address when none is injected.
	DefaultAddr = ":8080"
	// DefaultAssetStatusAddr is the private readiness listen address.
	DefaultAssetStatusAddr = ":8081"
)

// Deployment is what one standalone process is assembled from. Every dependency
// the deployment must inject is a field: the process never falls back to a
// same-process window host or to the caller's credentials.
type Deployment struct {
	// Addr is the listen address; defaults to DefaultAddr.
	Addr string
	// VolumeRoot is the directory the volume mounts live under; required.
	VolumeRoot string
	// VolumeNamespace bounds the Volume API reads; empty reads every namespace.
	VolumeNamespace string
	// WindowVerificationDir holds the delivered mTLS identity, authority and
	// private verification address; required.
	WindowVerificationDir string
	// EntryOrigin is the window entry's origin; empty uses the product default.
	EntryOrigin string
	// Kubeconfig is the cluster credentials file; empty means in-cluster.
	Kubeconfig string
	// Log records failures; nil discards them.
	Log *slog.Logger
	// Now supplies the clock; nil reads the wall clock.
	Now func() time.Time
	// Splitter is the injected KOSD-C-130 asset splitter snapshot.
	Splitter SplitterConfig
	// AssetStatusAddr is the private readiness listen address (KOSD-C-130).
	AssetStatusAddr string
}

// FromEnvironment reads the deployment inputs. A required input that is missing
// is returned as one error naming every missing variable, so the process
// refuses to start instead of serving without an injection.
func FromEnvironment(getenv func(string) string) (Deployment, error) {
	deployment := Deployment{
		Addr:                  strings.TrimSpace(getenv(EnvAddr)),
		VolumeRoot:            strings.TrimSpace(getenv(EnvVolumeRoot)),
		VolumeNamespace:       strings.TrimSpace(getenv(EnvVolumeNamespace)),
		WindowVerificationDir: strings.TrimSpace(getenv(EnvWindowVerificationDir)),
		EntryOrigin:           strings.TrimSpace(getenv(EnvEntryOrigin)),
		Kubeconfig:            strings.TrimSpace(getenv(EnvKubeconfig)),
		Splitter:              LoadSplitterConfig(getenv),
		AssetStatusAddr:       strings.TrimSpace(getenv(EnvAssetStatusAddr)),
	}
	if deployment.Addr == "" {
		deployment.Addr = DefaultAddr
	}
	if deployment.AssetStatusAddr == "" {
		deployment.AssetStatusAddr = DefaultAssetStatusAddr
	}
	if deployment.EntryOrigin == "" {
		deployment.EntryOrigin = product.DefaultEntryOrigin
	}
	var missing []string
	if deployment.VolumeRoot == "" {
		missing = append(missing, EnvVolumeRoot)
	}
	if deployment.WindowVerificationDir == "" {
		missing = append(missing, EnvWindowVerificationDir)
	}
	if len(missing) > 0 {
		return Deployment{}, fmt.Errorf("dataplane: refusing to start: %s must be injected",
			strings.Join(missing, " and "))
	}
	return deployment, nil
}

// NewStandalone builds the data plane a standalone process serves. The cluster
// access comes from the deployment, never from a window host in this process.
func NewStandalone(deployment Deployment) (*Service, error) {
	return newStandalone(deployment, rest.InClusterConfig)
}

// newStandalone is NewStandalone with the in-cluster resolver as a parameter,
// so a unit case can drive the credential decision on a host that has no
// service account and does not read one.
func newStandalone(deployment Deployment, inCluster func() (*rest.Config, error)) (*Service, error) {
	if deployment.VolumeRoot == "" {
		return nil, fmt.Errorf("dataplane: refusing to start: %s must be injected", EnvVolumeRoot)
	}
	if deployment.WindowVerificationDir == "" {
		return nil, fmt.Errorf("dataplane: refusing to start: %s must be injected", EnvWindowVerificationDir)
	}
	if err := requireDirectory(EnvVolumeRoot, deployment.VolumeRoot); err != nil {
		return nil, err
	}
	if err := requireDirectory(EnvWindowVerificationDir, deployment.WindowVerificationDir); err != nil {
		return nil, err
	}
	verification, err := WindowVerificationFromDirectory(deployment.WindowVerificationDir, deployment.Now)
	if err != nil {
		return nil, err
	}
	config, err := clusterConfig(deployment.Kubeconfig, inCluster)
	if err != nil {
		return nil, err
	}
	client, err := dynamic.NewForConfig(config)
	if err != nil {
		return nil, fmt.Errorf("dataplane: build the cluster client: %w", err)
	}
	return New(Config{
		Tokens:      verification,
		EntryOrigin: deployment.EntryOrigin,
		Volumes:     ClusterVolumes{Dynamic: client, Namespace: deployment.VolumeNamespace, Now: deployment.Now},
		Roots:       DirectoryRoots{Base: deployment.VolumeRoot},
		Log:         deployment.Log,
		Now:         deployment.Now,
		Splitter:    deployment.Splitter,
	})
}

// clusterConfig resolves the cluster credentials the data plane runs with. An
// injected kubeconfig wins; otherwise inCluster supplies the pod's service
// account, and its absence is the refusal.
func clusterConfig(kubeconfig string, inCluster func() (*rest.Config, error)) (*rest.Config, error) {
	if kubeconfig != "" {
		config, err := clientcmd.BuildConfigFromFlags("", kubeconfig)
		if err != nil {
			return nil, fmt.Errorf("dataplane: read %s: %w", EnvKubeconfig, err)
		}
		return config, nil
	}
	config, err := inCluster()
	if err != nil {
		return nil, fmt.Errorf("dataplane: refusing to start: no %s and no in-cluster service account: %w",
			EnvKubeconfig, err)
	}
	return config, nil
}

// requireDirectory refuses a volume root the process cannot serve.
func requireDirectory(name, path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("dataplane: refusing to start: %s: %w", name, err)
	}
	if !info.IsDir() {
		return fmt.Errorf("dataplane: refusing to start: %s is not a directory", name)
	}
	return nil
}

// requireFile refuses a required file the process cannot read at startup.
func requireFile(name, path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("dataplane: refusing to start: %s: %w", name, err)
	}
	if info.IsDir() {
		return fmt.Errorf("dataplane: refusing to start: %s is a directory", name)
	}
	if _, err := os.ReadFile(path); err != nil {
		return fmt.Errorf("dataplane: refusing to start: %s: %w", name, err)
	}
	return nil
}

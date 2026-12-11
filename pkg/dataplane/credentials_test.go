package dataplane

// The cases below decide the standalone process's cluster credentials from a
// controlled input: an injected kubeconfig file, or an in-cluster resolver the
// case supplies. Neither reads the host's own service account.

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"k8s.io/client-go/rest"
)

// TestClusterConfig__refusesAHostWithNeitherKubeconfigNorServiceAccount checks
// the startup refusal: when no kubeconfig is injected and the in-cluster
// resolver finds no service account, the reason names the missing injection.
func TestClusterConfig__refusesAHostWithNeitherKubeconfigNorServiceAccount(t *testing.T) {
	missing := errors.New("open /var/run/secrets/kubernetes.io/serviceaccount/token: no such file")
	_, err := clusterConfig("", func() (*rest.Config, error) { return nil, missing })
	if err == nil {
		t.Fatalf("clusterConfig = no error, want the refusal")
	}
	if !strings.Contains(err.Error(), EnvKubeconfig) {
		t.Fatalf("clusterConfig = %v, want it to name %s", err, EnvKubeconfig)
	}
	if !errors.Is(err, missing) {
		t.Fatalf("clusterConfig = %v, want it to carry the resolver's cause", err)
	}
}

// TestClusterConfig__usesTheInjectedKubeconfigInsteadOfTheServiceAccount checks
// that a kubeconfig file wins and the in-cluster resolver is never consulted,
// so a host's own identity cannot stand in for the injected one.
func TestClusterConfig__usesTheInjectedKubeconfigInsteadOfTheServiceAccount(t *testing.T) {
	path := filepath.Join(t.TempDir(), "kubeconfig")
	content := `apiVersion: v1
kind: Config
clusters:
- cluster:
    server: https://injected.example:6443
  name: injected
contexts:
- context:
    cluster: injected
    user: injected
  name: injected
current-context: injected
users:
- name: injected
  user:
    token: injected-token
`
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write the kubeconfig: %v", err)
	}

	config, err := clusterConfig(path, func() (*rest.Config, error) {
		t.Fatalf("the in-cluster resolver ran although a kubeconfig was injected")
		return nil, nil
	})
	if err != nil {
		t.Fatalf("clusterConfig = %v, want the injected kubeconfig", err)
	}
	if config.Host != "https://injected.example:6443" {
		t.Fatalf("cluster host = %q, want the injected server", config.Host)
	}
}

package dataplane_test

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/tsic404/kos-filemanager/pkg/dataplane"
	"github.com/tsic404/kos-filemanager/pkg/product"
)

// TestFromEnvironmentRefusesAMissingInjection proves the process does not start
// with an authorization input left out (KOSD-C-131).
func TestFromEnvironmentRefusesAMissingInjection(t *testing.T) {
	_, err := dataplane.FromEnvironment(func(name string) string {
		switch name {
		case dataplane.EnvAddr:
			return ":9000"
		default:
			return ""
		}
	})
	if err == nil {
		t.Fatal("a deployment without any injection started")
	}
	for _, name := range []string{dataplane.EnvVolumeRoot, dataplane.EnvWindowVerificationDir} {
		if !strings.Contains(err.Error(), name) {
			t.Fatalf("error %q does not name the missing %s", err, name)
		}
	}
}

// get sends one request to a handler in this process and decodes the answer.
func get(t *testing.T, handler http.Handler, path string, headers map[string]string) (int, map[string]any) {
	t.Helper()
	response := callHandler(t, handler, http.MethodGet, path, nil, headers)
	defer response.Body.Close()
	raw, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatalf("read the answer: %v", err)
	}
	decoded := map[string]any{}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &decoded); err != nil {
			t.Fatalf("decode %q: %v", raw, err)
		}
	}
	return response.StatusCode, decoded
}

// kubeconfigOf writes a minimal kubeconfig a client can be built from. The
// address is never dialed by the cases that only assert the assembly.
func kubeconfigOf(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "kubeconfig")
	content := `apiVersion: v1
kind: Config
clusters:
- name: test
  cluster:
    server: https://127.0.0.1:1
contexts:
- name: test
  context:
    cluster: test
    user: test
current-context: test
users:
- name: test
  user:
    token: test
`
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write the kubeconfig: %v", err)
	}
	return path
}

// validVerificationDir writes a syntactically usable delivered identity for a
// verification address no case dials.
func validVerificationDir(t *testing.T, address string) string {
	t.Helper()
	authority := newTestAuthority(t)
	clientCert, clientKey, _ := authority.issue(t, "kos-filemanager", nil, nil, []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth})
	return writeVerificationDir(t, address, clientCert, clientKey, authority.certPEM)
}

// TestFromEnvironmentKeepsTheInjectedValues proves a complete deployment is read
// as it was injected, and that the address and entry origin fall back to the
// product defaults.
func TestFromEnvironmentKeepsTheInjectedValues(t *testing.T) {
	values := map[string]string{
		dataplane.EnvVolumeRoot:            "/srv/volumes",
		dataplane.EnvWindowVerificationDir: "/run/kos/window-verification",
		dataplane.EnvKubeconfig:            "/etc/kos/kubeconfig",
	}
	deployment, err := dataplane.FromEnvironment(func(name string) string { return values[name] })
	if err != nil {
		t.Fatalf("read the deployment: %v", err)
	}
	if deployment.Addr != dataplane.DefaultAddr {
		t.Fatalf("address = %q, want the default %q", deployment.Addr, dataplane.DefaultAddr)
	}
	if deployment.VolumeRoot != values[dataplane.EnvVolumeRoot] || deployment.WindowVerificationDir != values[dataplane.EnvWindowVerificationDir] {
		t.Fatalf("deployment = %+v, want the injected values", deployment)
	}
	if deployment.EntryOrigin != product.DefaultEntryOrigin {
		t.Fatalf("entry origin = %q, want the product default %q", deployment.EntryOrigin, product.DefaultEntryOrigin)
	}
	if deployment.AssetStatusAddr != dataplane.DefaultAssetStatusAddr {
		t.Fatalf("asset status address = %q, want the default %q", deployment.AssetStatusAddr, dataplane.DefaultAssetStatusAddr)
	}
	if deployment.Splitter.Valid {
		t.Fatalf("splitter = %+v, want an unbound config when no asset values are injected", deployment.Splitter)
	}
	authority := newTestAuthority(t)
	values[dataplane.EnvAssetUpstream] = "https://assets.internal.example"
	values[dataplane.EnvAssetUpstreamCA] = string(authority.certPEM)
	values[dataplane.EnvAssetConfigUID] = "config-uid"
	values[dataplane.EnvAssetConfigVersion] = "7"
	values[dataplane.EnvAssetPodUID] = "pod-uid"
	values[dataplane.EnvAssetStatusAddr] = "127.0.0.1:9443"
	deployment, err = dataplane.FromEnvironment(func(name string) string { return values[name] })
	if err != nil {
		t.Fatalf("read the deployment with asset wiring: %v", err)
	}
	if !deployment.Splitter.Valid || deployment.Splitter.Upstream != "https://assets.internal.example" ||
		deployment.Splitter.ConfigUID != "config-uid" || deployment.Splitter.Version != "7" ||
		deployment.Splitter.PodUID != "pod-uid" {
		t.Fatalf("splitter = %+v, want the injected asset wiring", deployment.Splitter)
	}
	if deployment.AssetStatusAddr != "127.0.0.1:9443" {
		t.Fatalf("asset status address = %q, want the injected address", deployment.AssetStatusAddr)
	}
	values[dataplane.EnvEntryOrigin] = "https://files.example"
	deployment, err = dataplane.FromEnvironment(func(name string) string { return values[name] })
	if err != nil {
		t.Fatalf("read the deployment with an entry origin: %v", err)
	}
	if deployment.EntryOrigin != "https://files.example" {
		t.Fatalf("entry origin = %q, want the injected origin", deployment.EntryOrigin)
	}
}

// TestNewStandaloneRefusesUnusableInputs proves a path that cannot be served
// stops the process, rather than surfacing as a request-time refusal.
func TestNewStandaloneRefusesUnusableInputs(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "file")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatalf("write a file: %v", err)
	}
	verificationDir := validVerificationDir(t, "https://127.0.0.1:1/verify")
	for name, deployment := range map[string]dataplane.Deployment{
		"no volume root":             {WindowVerificationDir: verificationDir},
		"no verification dir":        {VolumeRoot: root},
		"missing root":               {VolumeRoot: filepath.Join(root, "absent"), WindowVerificationDir: verificationDir},
		"root is a file":             {VolumeRoot: file, WindowVerificationDir: verificationDir},
		"verification dir is a file": {VolumeRoot: root, WindowVerificationDir: file},
		"missing kubeconfig":         {VolumeRoot: root, WindowVerificationDir: verificationDir, Kubeconfig: filepath.Join(root, "absent")},
	} {
		if _, err := dataplane.NewStandalone(deployment); err == nil {
			t.Fatalf("%s started", name)
		}
	}
}

// TestWindowVerificationResolvesLiveTokens proves the per-request verifier
// answers the lifecycle the control plane keeps: a live token resolves to its
// account and window, and an unknown or withdrawn token is rejected on the next
// request because no answer is cached (KOSD-C-131).
func TestWindowVerificationResolvesLiveTokens(t *testing.T) {
	authority := newTestAuthority(t)
	var live atomic.Bool
	live.Store(true)
	server := startVerificationServer(t, authority, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.Header.Get("Authorization") != "Bearer test-live-token" || !live.Load() {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"account":"alice","windowId":"window-1"}`))
	}))
	clientCert, clientKey, _ := authority.issue(t, "kos-filemanager", nil, nil, []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth})
	verifier, err := dataplane.WindowVerificationFromDirectory(writeVerificationDir(t, server.URL, clientCert, clientKey, authority.certPEM), nil)
	if err != nil {
		t.Fatalf("build the verification client: %v", err)
	}
	binding, err := verifier.Authenticate(context.Background(), "test-live-token")
	if err != nil {
		t.Fatalf("authenticate a live token: %v", err)
	}
	if binding.Account != "alice" || binding.WindowID != "window-1" {
		t.Fatalf("binding = %+v, want alice/window-1", binding)
	}
	if _, err := verifier.Authenticate(context.Background(), "unknown-value"); !errors.Is(err, dataplane.ErrTokenInvalid) {
		t.Fatalf("an unknown token = %v, want ErrTokenInvalid", err)
	}
	live.Store(false)
	if _, err := verifier.Authenticate(context.Background(), "test-live-token"); !errors.Is(err, dataplane.ErrTokenInvalid) {
		t.Fatalf("a revoked token = %v, want ErrTokenInvalid", err)
	}
}

// TestStandaloneServesHealthAndRefusesWithoutAToken proves the assembled process
// answers the manifest's health address and still refuses an unauthenticated
// read (KOSD-C-73, FILE-C-1).
func TestStandaloneServesHealthAndRefusesWithoutAToken(t *testing.T) {
	root := t.TempDir()
	authority := newTestAuthority(t)
	server := startVerificationServer(t, authority, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.Header.Get("Authorization") != "Bearer test-live-token" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"account":"alice","windowId":"window-1"}`))
	}))
	clientCert, clientKey, _ := authority.issue(t, "kos-filemanager", nil, nil, []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth})
	verificationDir := writeVerificationDir(t, server.URL, clientCert, clientKey, authority.certPEM)
	service, err := dataplane.NewStandalone(dataplane.Deployment{
		VolumeRoot: root, WindowVerificationDir: verificationDir, EntryOrigin: product.DefaultEntryOrigin,
		Kubeconfig: kubeconfigOf(t),
	})
	if err != nil {
		t.Fatalf("assemble the standalone data plane: %v", err)
	}
	handler := service.Handler()
	status, body := get(t, handler, "/healthz", nil)
	if status != http.StatusOK {
		t.Fatalf("health = %d %v, want 200", status, body)
	}
	status, body = get(t, handler, "/files/window", nil)
	if status != http.StatusUnauthorized {
		t.Fatalf("window without a token = %d %v, want 401", status, body)
	}
	status, body = get(t, handler, "/files/window", map[string]string{
		"Authorization": "Bearer test-live-token",
	})
	if status == http.StatusUnauthorized {
		t.Fatalf("a live token was refused: %d %v", status, body)
	}
}

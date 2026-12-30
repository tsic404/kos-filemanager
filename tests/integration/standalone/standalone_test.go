// Package standalone drives the built data-plane process the way a deployment
// does: the four inputs come from the environment, the cluster is a real API
// server, and the port and the signal are the host's own (FILE-C-1,
// KOSD-C-75).
package standalone

// This is contract evidence rather than a unit case: the process reads its
// cluster credentials, the volume projection and the published token table from
// outside itself, so it needs an API server and a published table to prove the
// deployment wiring. Every wait here has a deadline, each child process has one
// Wait path that also drains its output, and a timeout stops the process before
// the case reads diagnostics, so a failing case cannot leave a listener or a
// zombie behind.

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"

	"github.com/tsic404/kosd/tests/acceptance/harness"
)

// client is the HTTP client every assertion uses: its deadline covers the
// connection, the headers and the body, so a peer that never answers cannot
// outlive the case.
var client = &http.Client{Timeout: 10 * time.Second}

// process is one built data-plane process a case drives. A single goroutine
// waits for it, so the exit status and the drained stderr are available as soon
// as done is closed.
type process struct {
	command *exec.Cmd
	// env is exactly what the process was started with, so a case can start a
	// second one against the same deployment.
	env []string
	// address is the loopback address the process serves.
	address string
	// token is the window token the published table carries.
	token  string
	stderr bytes.Buffer
	done   chan struct{}
	// waitErr is written before done is closed.
	waitErr error
}

// wait returns whether the process ended inside the deadline. A process still
// running at the deadline is killed and still waited for, so its output is
// complete before the caller reads stderr.
func (p *process) wait(within time.Duration) (bool, error) {
	select {
	case <-p.done:
		return true, p.waitErr
	case <-time.After(within):
		_ = p.command.Process.Kill()
		<-p.done
		return false, p.waitErr
	}
}

// binary builds the command once per case and returns its path. The package is
// named by its module path so the build does not depend on this directory's
// depth, and the build itself has a deadline.
func binary(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "kos-filemanager-dataplane")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	build := exec.CommandContext(ctx, "go", "build", "-o", path,
		"github.com/tsic404/kos-filemanager/cmd/kos-filemanager-dataplane")
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build the command: %v\n%s", err, output)
	}
	return path
}

// launch starts the built command with one environment and starts the single
// goroutine that reaps it. The process is killed in cleanup unless a case
// stopped it first.
func launch(t *testing.T, env []string, address, token string) *process {
	t.Helper()
	running := &process{command: exec.Command(binary(t)), env: env,
		address: address, token: token, done: make(chan struct{})}
	running.command.Env = env
	running.command.Stderr = &running.stderr
	if err := running.command.Start(); err != nil {
		t.Fatalf("start the process: %v", err)
	}
	go func() {
		running.waitErr = running.command.Wait()
		close(running.done)
	}()
	t.Cleanup(func() {
		_ = running.command.Process.Kill()
		running.wait(10 * time.Second)
	})
	return running
}

// startProcess starts the built command against a real API server, a real
// volume directory and a private mutual-TLS verification entry, then waits
// until it answers (KOSD-C-131).
func startProcess(t *testing.T) *process {
	t.Helper()
	cluster := harness.Start(t)
	cluster.Create(t, harness.Volume(harness.Namespace, "alice-data", map[string]any{
		"owner": "alice", "capacity": "1Gi",
	}))
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, harness.Namespace, "alice-data"), 0o755); err != nil {
		t.Fatalf("create the volume directory: %v", err)
	}
	value := "delivered-token-value"
	verificationDir := verificationIdentity(t, value)

	address := freeAddress(t)
	env := []string{
		"PATH=" + os.Getenv("PATH"),
		"KOS_FILEMANAGER_ADDR=" + address,
		"KOS_FILEMANAGER_VOLUME_ROOT=" + root,
		"KOS_FILEMANAGER_WINDOW_VERIFICATION_DIR=" + verificationDir,
		"KOS_FILEMANAGER_ENTRY_ORIGIN=https://filemanager.kos.local",
		"KOS_FILEMANAGER_KUBECONFIG=" + kubeconfigOf(t, cluster),
	}
	running := launch(t, env, address, value)
	waitForHealth(t, running)
	return running
}

// verificationIdentity runs a private HTTPS entry that requires a client
// certificate and answers the one live token, then writes the delivered
// identity files the process reads.
func verificationIdentity(t *testing.T, liveToken string) string {
	t.Helper()
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate the authority key: %v", err)
	}
	caTemplate := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test-window-verification-ca"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth, x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true, IsCA: true,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTemplate, caTemplate, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatalf("create the authority certificate: %v", err)
	}
	caCertificate, err := x509.ParseCertificate(caDER)
	if err != nil {
		t.Fatalf("parse the authority certificate: %v", err)
	}
	caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER})
	issue := func(commonName string, dnsNames []string, ips []net.IP, usages []x509.ExtKeyUsage) ([]byte, []byte, tls.Certificate) {
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatalf("generate the leaf key: %v", err)
		}
		template := &x509.Certificate{
			SerialNumber: big.NewInt(time.Now().UnixNano()), Subject: pkix.Name{CommonName: commonName},
			NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
			KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: usages, DNSNames: dnsNames, IPAddresses: ips,
		}
		der, err := x509.CreateCertificate(rand.Reader, template, caCertificate, &key.PublicKey, caKey)
		if err != nil {
			t.Fatalf("create the leaf certificate: %v", err)
		}
		certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
		keyDER, err := x509.MarshalECPrivateKey(key)
		if err != nil {
			t.Fatalf("encode the leaf key: %v", err)
		}
		keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
		pair, err := tls.X509KeyPair(certPEM, keyPEM)
		if err != nil {
			t.Fatalf("load the leaf pair: %v", err)
		}
		return certPEM, keyPEM, pair
	}
	_, _, serverPair := issue("verification-server", []string{"localhost"}, []net.IP{net.ParseIP("127.0.0.1")}, []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth})
	clientCertPEM, clientKeyPEM, _ := issue("kos-filemanager", nil, nil, []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth})
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(caPEM) {
		t.Fatal("the authority certificate did not load into a pool")
	}
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.Header.Get("Authorization") != "Bearer "+liveToken {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"account":"alice","windowId":"window-1"}`))
	}))
	server.TLS = &tls.Config{
		MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{serverPair},
		ClientAuth: tls.RequireAndVerifyClientCert, ClientCAs: pool,
	}
	server.StartTLS()
	t.Cleanup(server.Close)
	directory := t.TempDir()
	for name, content := range map[string][]byte{
		"tls.crt": clientCertPEM, "tls.key": clientKeyPEM, "ca.crt": caPEM, "address": []byte(server.URL),
	} {
		if err := os.WriteFile(filepath.Join(directory, name), content, 0o600); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	return directory
}

// TestProcess__servesAnAuthorizedVolume reads the volume list the way a window
// does, from the running process (FILE-C-1, KOSD-C-75).
func TestProcess__servesAnAuthorizedVolume(t *testing.T) {
	running := startProcess(t)
	status, body := call(t, "http://"+running.address+"/files/window", running.token)
	if status != http.StatusOK {
		t.Fatalf("window = %d %v, want 200", status, body)
	}
	items, _ := body["volumes"].([]any)
	if len(items) != 1 {
		t.Fatalf("volumes = %v, want the account's one volume", body["volumes"])
	}
	entry, _ := items[0].(map[string]any)
	if entry["name"] != "alice-data" {
		t.Fatalf("volume = %v, want alice-data", entry)
	}
	// A value the host never published stays unauthenticated.
	if status, _ := call(t, "http://"+running.address+"/files/window", "forged-value"); status != http.StatusUnauthorized {
		t.Fatalf("forged token = %d, want 401", status)
	}
}

// TestProcess__exitsCleanlyOnSIGTERM checks the graceful path on a real process:
// SIGTERM ends it with a clean exit inside the deadline, and the port stops
// answering.
func TestProcess__exitsCleanlyOnSIGTERM(t *testing.T) {
	running := startProcess(t)
	base := "http://" + running.address
	if err := running.command.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatalf("signal the process: %v", err)
	}
	exited, err := running.wait(15 * time.Second)
	if !exited {
		t.Fatalf("the process did not exit within the deadline\n%s", running.stderr.String())
	}
	if err != nil {
		t.Fatalf("process after SIGTERM = %v, want a clean exit\n%s", err, running.stderr.String())
	}
	if response, err := client.Get(base + "/healthz"); err == nil {
		response.Body.Close()
		t.Fatalf("the process still answers %s after stopping", base)
	}
}

// TestProcess__reportsAnAddressAlreadyInUse checks the listen failure on a real
// host: a second process given the first one's address exits non-zero instead of
// serving on another port.
func TestProcess__reportsAnAddressAlreadyInUse(t *testing.T) {
	first := startProcess(t)
	env := append([]string(nil), first.env...)
	for index, pair := range env {
		if strings.HasPrefix(pair, "KOS_FILEMANAGER_ADDR=") {
			env[index] = "KOS_FILEMANAGER_ADDR=" + first.address
		}
	}
	second := launch(t, env, first.address, first.token)

	exited, err := second.wait(15 * time.Second)
	if !exited {
		t.Fatalf("a second process did not exit within the deadline\n%s", second.stderr.String())
	}
	if err == nil {
		t.Fatalf("a second process on %s exited cleanly, want the bind failure", first.address)
	}
	if !bytes.Contains(second.stderr.Bytes(), []byte("address already in use")) {
		t.Fatalf("the process said %q, want the bind failure", second.stderr.String())
	}
}

// waitForHealth polls the health route until the process answers, fails when it
// exits first, and stops it before reading diagnostics when the deadline passes.
func waitForHealth(t *testing.T, running *process) {
	t.Helper()
	url := "http://" + running.address + "/healthz"
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case <-running.done:
			t.Fatalf("the process exited before it answered %s: %v\n%s",
				url, running.waitErr, running.stderr.String())
		default:
		}
		response, err := client.Get(url)
		if err == nil {
			response.Body.Close()
			if response.StatusCode == http.StatusOK {
				return
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	_ = running.command.Process.Kill()
	running.wait(10 * time.Second)
	t.Fatalf("the process never answered %s: %s", url, running.stderr.String())
}

// call sends one window read with a bearer token.
func call(t *testing.T, url, token string) (int, map[string]any) {
	t.Helper()
	request, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		t.Fatalf("build the request: %v", err)
	}
	request.Header.Set("Authorization", "Bearer "+token)
	response, err := client.Do(request)
	if err != nil {
		t.Fatalf("send the request: %v", err)
	}
	defer response.Body.Close()
	raw, _ := io.ReadAll(response.Body)
	decoded := map[string]any{}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &decoded); err != nil {
			t.Fatalf("decode %q: %v", raw, err)
		}
	}
	return response.StatusCode, decoded
}

// kubeconfigOf writes the test cluster's credentials as the file the process
// reads, so the deployment injects cluster access the way a manifest does.
func kubeconfigOf(t *testing.T, cluster *harness.Cluster) string {
	t.Helper()
	config := clientcmdapi.Config{
		Clusters: map[string]*clientcmdapi.Cluster{
			"test": {Server: cluster.Config.Host, CertificateAuthorityData: cluster.Config.CAData},
		},
		AuthInfos: map[string]*clientcmdapi.AuthInfo{
			"test": {Token: cluster.Config.BearerToken, ClientCertificateData: cluster.Config.CertData,
				ClientKeyData: cluster.Config.KeyData},
		},
		Contexts: map[string]*clientcmdapi.Context{
			"test": {Cluster: "test", AuthInfo: "test"},
		},
		CurrentContext: "test",
	}
	path := filepath.Join(t.TempDir(), "kubeconfig")
	if err := clientcmd.WriteToFile(config, path); err != nil {
		t.Fatalf("write the kubeconfig: %v", err)
	}
	return path
}

// freeAddress reserves one loopback port for a case's process.
func freeAddress(t *testing.T) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve an address: %v", err)
	}
	address := listener.Addr().String()
	if err := listener.Close(); err != nil {
		t.Fatalf("release the address: %v", err)
	}
	return address
}

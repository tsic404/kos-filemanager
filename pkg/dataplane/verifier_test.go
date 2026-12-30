package dataplane_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/tsic404/kos-filemanager/pkg/dataplane"
)

// testAuthority is a throwaway certificate authority for the mutual-TLS
// verification cases.
type testAuthority struct {
	cert    *x509.Certificate
	key     *ecdsa.PrivateKey
	certPEM []byte
	keyPEM  []byte
	pool    *x509.CertPool
}

func newTestAuthority(t *testing.T) testAuthority {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate the authority key: %v", err)
	}
	template := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "test-window-verification-ca"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth, x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("create the authority certificate: %v", err)
	}
	certificate, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatalf("parse the authority certificate: %v", err)
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatalf("encode the authority key: %v", err)
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(certPEM) {
		t.Fatal("the authority certificate did not load into a pool")
	}
	return testAuthority{cert: certificate, key: key, certPEM: certPEM, keyPEM: keyPEM, pool: pool}
}

func (a testAuthority) issue(t *testing.T, commonName string, dnsNames []string, ips []net.IP, usages []x509.ExtKeyUsage) ([]byte, []byte, tls.Certificate) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate the leaf key: %v", err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()),
		Subject:      pkix.Name{CommonName: commonName},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  usages,
		DNSNames:     dnsNames,
		IPAddresses:  ips,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, a.cert, &key.PublicKey, a.key)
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

// startVerificationServer runs a private HTTPS server that requires a client
// certificate signed by authority.
func startVerificationServer(t *testing.T, authority testAuthority, handler http.Handler) *httptest.Server {
	t.Helper()
	_, _, serverPair := authority.issue(t, "verification-server", []string{"localhost"}, []net.IP{net.ParseIP("127.0.0.1")}, []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth})
	server := httptest.NewUnstartedServer(handler)
	server.TLS = &tls.Config{
		MinVersion:   tls.VersionTLS12,
		Certificates: []tls.Certificate{serverPair},
		ClientAuth:   tls.RequireAndVerifyClientCert,
		ClientCAs:    authority.pool,
	}
	server.StartTLS()
	t.Cleanup(server.Close)
	return server
}

// writeVerificationDir writes the identity directory the installation delivers.
func writeVerificationDir(t *testing.T, address string, clientCertPEM, clientKeyPEM, caPEM []byte) string {
	t.Helper()
	directory := t.TempDir()
	for name, content := range map[string][]byte{
		"tls.crt": clientCertPEM,
		"tls.key": clientKeyPEM,
		"ca.crt":  caPEM,
		"address": []byte(address),
	} {
		if err := os.WriteFile(filepath.Join(directory, name), content, 0o600); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	return directory
}

// TestWindowVerification__mapsControlPlaneAnswers pins the response contract:
// 200 with the account and window identity succeeds, 401 is a token rejection,
// and every other status or unconfirmable body leaves validity undetermined.
func TestWindowVerification__mapsControlPlaneAnswers(t *testing.T) {
	authority := newTestAuthority(t)
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.RawQuery != "" || r.ContentLength > 0 {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		switch r.Header.Get("Authorization") {
		case "Bearer good-token":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"account":"alice","windowId":"window-1"}`))
		case "Bearer rejected-token":
			w.WriteHeader(http.StatusUnauthorized)
		case "Bearer forbidden-token":
			w.WriteHeader(http.StatusForbidden)
		case "Bearer garbled-token":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"account":"alice"}`))
		case "Bearer extra-token":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"account":"alice","windowId":"window-1","extra":true}`))
		default:
			w.WriteHeader(http.StatusUnauthorized)
		}
	})
	server := startVerificationServer(t, authority, handler)
	clientCert, clientKey, _ := authority.issue(t, "kos-filemanager", nil, nil, []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth})
	verifier, err := dataplane.WindowVerificationFromDirectory(writeVerificationDir(t, server.URL, clientCert, clientKey, authority.certPEM), nil)
	if err != nil {
		t.Fatalf("build the verification client: %v", err)
	}
	binding, err := verifier.Authenticate(context.Background(), "good-token")
	if err != nil {
		t.Fatalf("authenticate a valid token: %v", err)
	}
	if binding.Account != "alice" || binding.WindowID != "window-1" {
		t.Fatalf("binding = %+v, want alice/window-1", binding)
	}
	if _, err := verifier.Authenticate(context.Background(), "rejected-token"); !errors.Is(err, dataplane.ErrTokenInvalid) {
		t.Fatalf("rejected token = %v, want ErrTokenInvalid", err)
	}
	for _, token := range []string{"forbidden-token", "garbled-token", "extra-token"} {
		if _, err := verifier.Authenticate(context.Background(), token); !errors.Is(err, dataplane.ErrVerifyUnavailable) {
			t.Fatalf("token %q = %v, want ErrVerifyUnavailable", token, err)
		}
	}
}

// TestWindowVerification__refusesAnUnusableChannel pins the 503 side of the
// contract: a server that refuses the client identity, is unreachable or whose
// address is not private HTTPS leaves validity undetermined, never accepted.
func TestWindowVerification__refusesAnUnusableChannel(t *testing.T) {
	authority := newTestAuthority(t)
	server := startVerificationServer(t, authority, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"account":"alice","windowId":"window-1"}`))
	}))
	other := newTestAuthority(t)
	otherCert, otherKey, _ := other.issue(t, "kos-filemanager", nil, nil, []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth})
	verifier, err := dataplane.WindowVerificationFromDirectory(writeVerificationDir(t, server.URL, otherCert, otherKey, authority.certPEM), nil)
	if err != nil {
		t.Fatalf("build the verification client: %v", err)
	}
	if _, err := verifier.Authenticate(context.Background(), "good-token"); !errors.Is(err, dataplane.ErrVerifyUnavailable) {
		t.Fatalf("a refused client identity = %v, want ErrVerifyUnavailable", err)
	}
	clientCert, clientKey, _ := authority.issue(t, "kos-filemanager", nil, nil, []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth})
	if _, err := dataplane.WindowVerificationFromDirectory(writeVerificationDir(t, "http://127.0.0.1:1/verify", clientCert, clientKey, authority.certPEM), nil); err == nil {
		t.Fatal("a plain http verification address was accepted")
	}
}

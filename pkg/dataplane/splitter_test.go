package dataplane_test

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/tsic404/kos-filemanager/pkg/dataplane"
	"github.com/tsic404/kos-filemanager/pkg/product"
)

// splitterPlane builds a service with the given splitter snapshot over an
// empty volume set and the shared token table.
func splitterPlane(t *testing.T, splitter dataplane.SplitterConfig) *dataPlane {
	t.Helper()
	table := tokens{
		"alice-token": {
			AppID: product.AppID, Account: account, WindowID: "window-1",
			ExpiresAt: clock.Add(10 * time.Minute),
		},
	}
	service, err := dataplane.New(dataplane.Config{
		Tokens:   table,
		Volumes:  &volumes{},
		Splitter: splitter,
		Now:      func() time.Time { return clock },
	})
	if err != nil {
		t.Fatalf("build the data plane: %v", err)
	}
	return &dataPlane{t: t, handler: service.Handler(), tokens: table}
}

// assetUpstream starts an HTTPS asset service whose certificate the throwaway
// authority signs, and answers the readiness probe with the status it is told.
func assetUpstream(t *testing.T, authority testAuthority, readyStatus int, seen *http.Header) string {
	t.Helper()
	return assetUpstreamWith(t, authority, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if seen != nil {
			*seen = r.Header.Clone()
		}
		if r.URL.Path == dataplane.AssetReadyPath {
			w.WriteHeader(readyStatus)
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		_, _ = io.WriteString(w, "asset-bytes")
	}))
}

// assetUpstreamWith starts an HTTPS asset service running handler.
func assetUpstreamWith(t *testing.T, authority testAuthority, handler http.Handler) string {
	t.Helper()
	_, _, pair := authority.issue(t, "asset-upstream", []string{"localhost"},
		[]net.IP{net.ParseIP("127.0.0.1")}, []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth})
	server := httptest.NewUnstartedServer(handler)
	server.TLS = &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{pair}}
	server.StartTLS()
	t.Cleanup(server.Close)
	return server.URL
}

func boundSplitterConfig(t *testing.T, authority testAuthority, upstream string) dataplane.SplitterConfig {
	t.Helper()
	return dataplane.LoadSplitterConfig(func(name string) string {
		switch name {
		case dataplane.EnvAssetUpstream:
			return upstream
		case dataplane.EnvAssetUpstreamCA:
			return string(authority.certPEM)
		case dataplane.EnvAssetConfigUID:
			return "config-uid"
		case dataplane.EnvAssetConfigVersion:
			return "7"
		case dataplane.EnvAssetPodUID:
			return "pod-uid"
		default:
			return ""
		}
	})
}

// TestSplitter__unboundServesBusinessAndRefusesAssets checks KOSD-C-130's
// unbound state: valid asset requests answer 503, while the business branch
// still serves the window route.
func TestSplitter__unboundServesBusinessAndRefusesAssets(t *testing.T) {
	plane := splitterPlane(t, dataplane.SplitterConfig{})
	response := plane.do(http.MethodGet, "/app-assets/filemanager/icon.svg", nil, nil)
	defer response.Body.Close()
	if response.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("unbound asset = %d, want 503", response.StatusCode)
	}
	status, body := plane.callWithToken(http.MethodGet, "/files/window", "alice-token")
	if status != http.StatusOK {
		t.Fatalf("business window = %d %v, want 200", status, body)
	}
}

// TestSplitter__routesAssetsToUpstreamAndKeepsBusinessLocal checks KOSD-C-130's
// split: /app-assets goes to the injected BFF upstream without the application
// bearer, and /files stays on the local data plane.
func TestSplitter__routesAssetsToUpstreamAndKeepsBusinessLocal(t *testing.T) {
	authority := newTestAuthority(t)
	var forwarded http.Header
	var forwardedHost, forwardedURI string
	upstream := assetUpstreamWith(t, authority, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == dataplane.AssetReadyPath {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		forwarded = r.Header.Clone()
		forwardedHost = r.Host
		forwardedURI = r.URL.RequestURI()
		w.Header().Set("Content-Type", "application/octet-stream")
		_, _ = io.WriteString(w, "asset-bytes")
	}))
	plane := splitterPlane(t, boundSplitterConfig(t, authority, upstream))

	authHeader := "Bearer" + " app-token"
	assetCookie := dataplane.AssetCredentialCookieName + "=abc"
	response := plane.do(http.MethodGet, "/app-assets/filemanager/icon.svg?size=2", nil,
		map[string]string{
			"Authorization": authHeader,
			"Cookie":        assetCookie + "; __Host-kos_console_session=console; kos_bff_session=bff",
		})
	body, _ := io.ReadAll(response.Body)
	response.Body.Close()
	if response.StatusCode != http.StatusOK || string(body) != "asset-bytes" {
		t.Fatalf("asset = %d %q, want 200 asset-bytes", response.StatusCode, body)
	}
	if forwarded.Get("Authorization") != "" {
		t.Fatalf("asset upstream saw Authorization %q, want it stripped", forwarded.Get("Authorization"))
	}
	if forwarded.Get("Cookie") != assetCookie {
		t.Fatalf("asset upstream cookie = %q, want only the asset credential %q", forwarded.Get("Cookie"), assetCookie)
	}
	if forwardedHost != "example.com" {
		t.Fatalf("asset upstream saw host %q, want the public authority preserved", forwardedHost)
	}
	if forwardedURI != "/app-assets/filemanager/icon.svg?size=2" {
		t.Fatalf("asset upstream saw URI %q, want the original path and query", forwardedURI)
	}
	if status, window := plane.callWithToken(http.MethodGet, "/files/window", "alice-token"); status != http.StatusOK {
		t.Fatalf("business window = %d %v, want 200", status, window)
	}
}

// TestSplitter__rejectsInvalidPathsBeforeEitherBranch checks that a malformed
// raw path answers 400 and reaches neither upstream.
func TestSplitter__rejectsInvalidPathsBeforeEitherBranch(t *testing.T) {
	authority := newTestAuthority(t)
	upstream := assetUpstream(t, authority, http.StatusNoContent, nil)
	plane := splitterPlane(t, boundSplitterConfig(t, authority, upstream))
	for _, path := range []string{"/app-assets//x", "/app-assets/%2e%2e/x", "/files/%2Fsecret"} {
		response := plane.do(http.MethodGet, path, nil, nil)
		response.Body.Close()
		if response.StatusCode != http.StatusBadRequest {
			t.Fatalf("path %q = %d, want 400", path, response.StatusCode)
		}
	}
}

// TestSplitter__statusReportsLoadedIdentityAndReadiness checks KOSD-C-130's
// private readiness answer: the loaded pod/config identity plus ready or
// unavailable, and 503 while unbound.
func TestSplitter__statusReportsLoadedIdentityAndReadiness(t *testing.T) {
	authority := newTestAuthority(t)
	upstream := assetUpstream(t, authority, http.StatusNoContent, nil)
	plane := splitterPlane(t, boundSplitterConfig(t, authority, upstream))
	statusHandler := plane.handler.(interface{ StatusHandler() http.Handler }).StatusHandler()
	response := callHandler(t, statusHandler, http.MethodGet, dataplane.AssetStatusPath, nil, nil)
	var answer map[string]string
	if err := json.NewDecoder(response.Body).Decode(&answer); err != nil {
		t.Fatalf("decode the status: %v", err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusOK || answer["podUID"] != "pod-uid" ||
		answer["configUID"] != "config-uid" || answer["configResourceVersion"] != "7" ||
		answer["result"] != "ready" {
		t.Fatalf("status = %d %v, want ready identity", response.StatusCode, answer)
	}

	unreadyUpstream := assetUpstream(t, authority, http.StatusServiceUnavailable, nil)
	unready := splitterPlane(t, boundSplitterConfig(t, authority, unreadyUpstream))
	unreadyStatus := unready.handler.(interface{ StatusHandler() http.Handler }).StatusHandler()
	response = callHandler(t, unreadyStatus, http.MethodGet, dataplane.AssetStatusPath, nil, nil)
	answer = map[string]string{}
	if err := json.NewDecoder(response.Body).Decode(&answer); err != nil {
		t.Fatalf("decode the unready status: %v", err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusOK || answer["result"] != "unavailable" {
		t.Fatalf("unready status = %d %v, want unavailable", response.StatusCode, answer)
	}

	unbound := splitterPlane(t, dataplane.SplitterConfig{})
	unboundStatus := unbound.handler.(interface{ StatusHandler() http.Handler }).StatusHandler()
	response = callHandler(t, unboundStatus, http.MethodGet, dataplane.AssetStatusPath, nil, nil)
	response.Body.Close()
	if response.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("unbound status = %d, want 503", response.StatusCode)
	}
}

// TestSplitter__readinessDoesNotFollowRedirects checks that a 3xx answer from
// the bound BFF readiness endpoint is unavailable and is not followed, even if
// another path on the same host would answer 204.
func TestSplitter__readinessDoesNotFollowRedirects(t *testing.T) {
	authority := newTestAuthority(t)
	readyCalls := 0
	upstream := assetUpstreamWith(t, authority, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case dataplane.AssetReadyPath:
			readyCalls++
			http.Redirect(w, r, "/internal/app-assets/ready-ok", http.StatusFound)
		case "/internal/app-assets/ready-ok":
			readyCalls++
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	plane := splitterPlane(t, boundSplitterConfig(t, authority, upstream))
	statusHandler := plane.handler.(interface{ StatusHandler() http.Handler }).StatusHandler()
	response := callHandler(t, statusHandler, http.MethodGet, dataplane.AssetStatusPath, nil, nil)
	var answer map[string]string
	if err := json.NewDecoder(response.Body).Decode(&answer); err != nil {
		t.Fatalf("decode the status: %v", err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusOK || answer["result"] != "unavailable" {
		t.Fatalf("status = %d %v, want unavailable for a redirected readiness answer", response.StatusCode, answer)
	}
	if readyCalls != 1 {
		t.Fatalf("readiness requests = %d, want 1 (no redirect follow)", readyCalls)
	}
}

// TestSplitter__statusPathIsNotOnThePublicHandler checks that the private
// readiness path is served only by the asset-status handler, never publicly.
func TestSplitter__statusPathIsNotOnThePublicHandler(t *testing.T) {
	plane := splitterPlane(t, dataplane.SplitterConfig{})
	response := plane.do(http.MethodGet, dataplane.AssetStatusPath, nil, nil)
	body, _ := io.ReadAll(response.Body)
	response.Body.Close()
	if response.StatusCode != http.StatusNotFound {
		t.Fatalf("public status path = %d %q, want 404", response.StatusCode, strings.TrimSpace(string(body)))
	}
}

package dataplane_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/tsic404/kos-filemanager/pkg/dataplane"
	"github.com/tsic404/kos-filemanager/pkg/product"
)

// recordingTokens counts verification calls and answers one fixed result.
type recordingTokens struct {
	calls   int
	binding dataplane.Binding
	err     error
}

// scopedVolumes answers an out-of-scope single-volume read.
type scopedVolumes struct{}

func (scopedVolumes) List(context.Context) ([]dataplane.ObservedVolume, error) { return nil, nil }

func (scopedVolumes) Get(context.Context, string, string) (dataplane.ObservedVolume, bool, error) {
	return dataplane.ObservedVolume{}, false, dataplane.ErrVolumeOutOfScope
}

func (r *recordingTokens) Authenticate(context.Context, string) (dataplane.Binding, error) {
	r.calls++
	if r.err != nil {
		return dataplane.Binding{}, r.err
	}
	return r.binding, nil
}

func sendRequest(t *testing.T, handler http.Handler, method, path string, headers http.Header) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequest(method, path, nil)
	for name, values := range headers {
		for _, value := range values {
			request.Header.Add(name, value)
		}
	}
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	return recorder
}

// TestOriginAndPreflight pins KOSD-C-130 on the data plane: the entry origin is
// the only accepted origin, GET and HEAD may omit it, every other request must
// carry it, refusals happen before token verification and never carry CORS
// headers, and a matching preflight answers without verifying a token.
func TestOriginAndPreflight(t *testing.T) {
	const entryOrigin = "https://filemanager.kos.local"
	verifier := &recordingTokens{binding: dataplane.Binding{AppID: product.AppID, Account: account, WindowID: "window-1"}}
	service, err := dataplane.New(dataplane.Config{Tokens: verifier, Volumes: &volumes{}, EntryOrigin: entryOrigin})
	if err != nil {
		t.Fatalf("build the data plane: %v", err)
	}
	handler := service.Handler()

	// Same-origin GET may omit Origin; no CORS header is added for a request
	// that did not present one.
	response := sendRequest(t, handler, http.MethodGet, "/files/window", http.Header{"Authorization": {"Bearer good"}})
	if response.Code != http.StatusOK {
		t.Fatalf("same-origin GET without Origin = %d %s, want 200", response.Code, response.Body.String())
	}
	if got := response.Header().Get("Access-Control-Allow-Origin"); got != "" {
		t.Fatalf("Access-Control-Allow-Origin = %q, want none without Origin", got)
	}

	// A matching Origin succeeds and carries the exact CORS header.
	verifier.calls = 0
	response = sendRequest(t, handler, http.MethodGet, "/files/window", http.Header{
		"Authorization": {"Bearer good"}, "Origin": {entryOrigin},
	})
	if response.Code != http.StatusOK || response.Header().Get("Access-Control-Allow-Origin") != entryOrigin {
		t.Fatalf("same-origin GET = %d %q, want 200 and the exact CORS header", response.Code, response.Header().Get("Access-Control-Allow-Origin"))
	}

	// Another origin, the opaque null origin and a duplicated Origin are refused
	// before any token check and get no CORS header.
	for name, origin := range map[string][]string{
		"foreign origin":   {"https://evil.example"},
		"null origin":      {"null"},
		"duplicate origin": {entryOrigin, entryOrigin},
	} {
		verifier.calls = 0
		response = sendRequest(t, handler, http.MethodGet, "/files/window", http.Header{
			"Authorization": {"Bearer good"}, "Origin": origin,
		})
		if response.Code != http.StatusForbidden {
			t.Fatalf("%s = %d %s, want 403", name, response.Code, response.Body.String())
		}
		if got := response.Header().Get("Access-Control-Allow-Origin"); got != "" {
			t.Fatalf("%s carried Access-Control-Allow-Origin %q", name, got)
		}
		if verifier.calls != 0 {
			t.Fatalf("%s verified the token %d times, want 0", name, verifier.calls)
		}
	}

	// A same-origin POST must present Origin; omitting it is refused before the
	// token check.
	verifier.calls = 0
	response = sendRequest(t, handler, http.MethodPost, "/files/volumes/team/docs/rename", http.Header{
		"Authorization": {"Bearer good"},
	})
	if response.Code != http.StatusForbidden || verifier.calls != 0 {
		t.Fatalf("same-origin POST without Origin = %d calls=%d, want 403 and no verification", response.Code, verifier.calls)
	}
	if got := response.Header().Get("Access-Control-Allow-Origin"); got != "" {
		t.Fatalf("refused POST carried Access-Control-Allow-Origin %q", got)
	}

	// A matching preflight answers without verifying a token.
	verifier.calls = 0
	response = sendRequest(t, handler, http.MethodOptions, "/files/window", http.Header{"Origin": {entryOrigin}})
	if response.Code != http.StatusNoContent || verifier.calls != 0 {
		t.Fatalf("preflight = %d calls=%d, want 204 without verification", response.Code, verifier.calls)
	}
	if response.Header().Get("Access-Control-Allow-Origin") != entryOrigin ||
		!strings.Contains(response.Header().Get("Access-Control-Allow-Methods"), "POST") ||
		!strings.Contains(response.Header().Get("Access-Control-Allow-Headers"), "Authorization") {
		t.Fatalf("preflight headers = %v, want the exact origin, methods and allowed headers", response.Header())
	}

	// A foreign-origin preflight is refused with no CORS header.
	response = sendRequest(t, handler, http.MethodOptions, "/files/window", http.Header{"Origin": {"https://evil.example"}})
	if response.Code != http.StatusForbidden || response.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("foreign preflight = %d %q, want 403 with no CORS header", response.Code, response.Header().Get("Access-Control-Allow-Origin"))
	}
}

// TestPathRuleRefusesBeforeAnyDecision pins the C-130 path rule at the data
// plane: an illegal raw path is answered 400 before origin or token checks.
func TestPathRuleRefusesBeforeAnyDecision(t *testing.T) {
	verifier := &recordingTokens{binding: dataplane.Binding{AppID: product.AppID, Account: account, WindowID: "window-1"}}
	service, err := dataplane.New(dataplane.Config{Tokens: verifier, Volumes: &volumes{}})
	if err != nil {
		t.Fatalf("build the data plane: %v", err)
	}
	handler := service.Handler()
	for _, path := range []string{
		"/files/%2e%2e/window",
		"/files/window%2Fextra",
		"/files/%5Cx",
	} {
		verifier.calls = 0
		response := sendRequest(t, handler, http.MethodGet, path, http.Header{"Authorization": {"Bearer good"}})
		if response.Code != http.StatusBadRequest {
			t.Fatalf("path %q = %d %s, want 400", path, response.Code, response.Body.String())
		}
		if code := errorCode(t, decodeBody(t, response.Body)); code != dataplane.CodePathInvalid {
			t.Fatalf("path %q code = %q, want %q", path, code, dataplane.CodePathInvalid)
		}
		if verifier.calls != 0 {
			t.Fatalf("path %q verified the token %d times, want 0", path, verifier.calls)
		}
	}
	response := sendRequest(t, handler, http.MethodGet, "/files/window", http.Header{"Authorization": {"Bearer good"}})
	if response.Code != http.StatusOK {
		t.Fatalf("valid path = %d %s, want 200", response.Code, response.Body.String())
	}
}

// TestBearerShapeIsCheckedBeforeVerification pins the KOSD-C-131 order: a
// malformed or multiple Bearer header answers 401 without calling the control
// plane, a valid shape reaches it, an authoritative rejection is 401 and an
// unavailable channel is 503.
func TestBearerShapeIsCheckedBeforeVerification(t *testing.T) {
	verifier := &recordingTokens{binding: dataplane.Binding{Account: account, WindowID: "window-1"}}
	service, err := dataplane.New(dataplane.Config{Tokens: verifier, Volumes: &volumes{}})
	if err != nil {
		t.Fatalf("build the data plane: %v", err)
	}
	handler := service.Handler()
	for name, headers := range map[string]http.Header{
		"two headers":    {"Authorization": {"Bearer a", "Bearer b"}},
		"tab separator":  {"Authorization": {"Bearer\ta"}},
		"middle equals":  {"Authorization": {"Bearer ab=cd"}},
		"space in token": {"Authorization": {"Bearer ab cd"}},
		"other scheme":   {"Authorization": {"Basic abc"}},
	} {
		verifier.calls = 0
		response := sendRequest(t, handler, http.MethodGet, "/files/window", headers)
		if response.Code != http.StatusUnauthorized {
			t.Fatalf("%s = %d %s, want 401", name, response.Code, response.Body.String())
		}
		if verifier.calls != 0 {
			t.Fatalf("%s verified the token %d times, want 0", name, verifier.calls)
		}
	}
	verifier.calls = 0
	verifier.err = dataplane.ErrVerifyUnavailable
	response := sendRequest(t, handler, http.MethodGet, "/files/window", http.Header{"Authorization": {"Bearer good"}})
	if response.Code != http.StatusServiceUnavailable {
		t.Fatalf("unavailable verification = %d %s, want 503", response.Code, response.Body.String())
	}
	if verifier.calls != 1 {
		t.Fatalf("verification calls = %d, want 1", verifier.calls)
	}
	if code := errorCode(t, decodeBody(t, response.Body)); code != dataplane.CodeServiceUnavailable {
		t.Fatalf("code = %q, want %q", code, dataplane.CodeServiceUnavailable)
	}
	verifier.err = dataplane.ErrTokenInvalid
	response = sendRequest(t, handler, http.MethodGet, "/files/window", http.Header{"Authorization": {"Bearer good"}})
	if response.Code != http.StatusUnauthorized {
		t.Fatalf("rejected token = %d %s, want 401", response.Code, response.Body.String())
	}
}

// TestOutOfScopeVolume__isForbidden pins the single-volume read refusal of a
// namespace-scoped backend: a volume in another namespace is domain
// unauthorized (403) with a readable reason, never a 503 read failure.
func TestOutOfScopeVolume__isForbidden(t *testing.T) {
	verifier := &recordingTokens{binding: dataplane.Binding{Account: account, WindowID: "window-1"}}
	service, err := dataplane.New(dataplane.Config{Tokens: verifier, Volumes: scopedVolumes{}})
	if err != nil {
		t.Fatalf("build the data plane: %v", err)
	}
	response := sendRequest(t, service.Handler(), http.MethodGet, "/files/volumes/other/foreign", http.Header{
		"Authorization": {"Bearer good"},
	})
	if response.Code != http.StatusForbidden {
		t.Fatalf("out-of-scope volume = %d %s, want 403", response.Code, response.Body.String())
	}
	if code := errorCode(t, decodeBody(t, response.Body)); code != dataplane.CodeVolumeUnauthorized {
		t.Fatalf("code = %q, want %q", code, dataplane.CodeVolumeUnauthorized)
	}
}

func decodeBody(t *testing.T, body io.Reader) map[string]any {
	t.Helper()
	answer := map[string]any{}
	if err := json.NewDecoder(body).Decode(&answer); err != nil {
		t.Fatalf("decode the answer: %v", err)
	}
	return answer
}

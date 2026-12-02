package dataplane_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/tsic404/kos-filemanager/pkg/dataplane"
)

// TestTokenTableDistinguishesUnavailableFromInvalid checks the classes the
// digest table answers with: a table that cannot be read or decoded leaves the
// token's validity undetermined, while a value the table does not carry or one
// past its deadline is a refusal of that token (KOSD-C-86).
func TestTokenTableDistinguishesUnavailableFromInvalid(t *testing.T) {
	now := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	missing := dataplane.TokenTable{Path: filepath.Join(t.TempDir(), "tokens.json"), Now: func() time.Time { return now }}
	if _, err := missing.Authenticate("any-value"); !errors.Is(err, dataplane.ErrTableUnavailable) {
		t.Fatalf("missing table = %v, want %v", err, dataplane.ErrTableUnavailable)
	}

	corrupt := filepath.Join(t.TempDir(), "tokens.json")
	if err := os.WriteFile(corrupt, []byte("not a table"), 0o600); err != nil {
		t.Fatalf("write a corrupt table: %v", err)
	}
	if _, err := (dataplane.TokenTable{Path: corrupt}).Authenticate("any-value"); !errors.Is(err, dataplane.ErrTableUnavailable) {
		t.Fatalf("corrupt table = %v, want %v", err, dataplane.ErrTableUnavailable)
	}

	live := "live-token-value"
	expired := "expired-token-value"
	path := writeTable(t,
		map[string]any{
			"digest": digestOf(t, live), "appId": "kos-filemanager", "account": "alice",
			"windowId": "window-1", "expiresAt": now.Add(10 * time.Minute),
		},
		map[string]any{
			"digest": digestOf(t, expired), "appId": "kos-filemanager", "account": "alice",
			"windowId": "window-2", "expiresAt": now.Add(-time.Minute),
		},
	)
	table := dataplane.TokenTable{Path: path, Now: func() time.Time { return now }}
	if _, err := table.Authenticate("unknown-value"); !errors.Is(err, dataplane.ErrTokenInvalid) {
		t.Fatalf("unknown token = %v, want %v", err, dataplane.ErrTokenInvalid)
	}
	if _, err := table.Authenticate(expired); !errors.Is(err, dataplane.ErrTokenInvalid) {
		t.Fatalf("expired token = %v, want %v", err, dataplane.ErrTokenInvalid)
	}
	if _, err := table.Authenticate(live); err != nil {
		t.Fatalf("live token = %v, want the published binding", err)
	}
}

// TestUnreadableTableAnswersServiceUnavailable checks the HTTP class: a table
// that is missing or cannot be decoded is answered as the service being unable
// to determine validity, never as an invalid token, and the answer changes once
// the table is readable again (KOSD-C-86).
func TestUnreadableTableAnswersServiceUnavailable(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tokens.json")
	service, err := dataplane.New(dataplane.Config{
		Tokens:  dataplane.TokenTable{Path: path},
		Volumes: &volumes{},
	})
	if err != nil {
		t.Fatalf("build the data plane: %v", err)
	}
	server := httptest.NewServer(service.Handler())
	t.Cleanup(server.Close)

	missing := readWindow(t, server, "live-token-value")
	if missing.status != http.StatusServiceUnavailable {
		t.Fatalf("missing table = %d %v, want %d", missing.status, missing.body, http.StatusServiceUnavailable)
	}
	if code := errorCode(t, missing.body); code != dataplane.CodeServiceUnavailable {
		t.Fatalf("code = %q, want %q", code, dataplane.CodeServiceUnavailable)
	}

	if err := os.WriteFile(path, []byte("not a table"), 0o600); err != nil {
		t.Fatalf("write a corrupt table: %v", err)
	}
	corrupt := readWindow(t, server, "live-token-value")
	if corrupt.status != http.StatusServiceUnavailable {
		t.Fatalf("corrupt table = %d %v, want %d", corrupt.status, corrupt.body, http.StatusServiceUnavailable)
	}

	// A readable table that does not carry the value refuses the token itself.
	if err := os.WriteFile(path, []byte(`{"tokens":[]}`), 0o600); err != nil {
		t.Fatalf("write an empty table: %v", err)
	}
	refused := readWindow(t, server, "live-token-value")
	if refused.status != http.StatusUnauthorized {
		t.Fatalf("unknown token = %d %v, want %d", refused.status, refused.body, http.StatusUnauthorized)
	}
	if code := errorCode(t, refused.body); code != dataplane.CodeTokenInvalid {
		t.Fatalf("code = %q, want %q", code, dataplane.CodeTokenInvalid)
	}
}

// windowAnswer is one answer to a window read.
type windowAnswer struct {
	status int
	body   map[string]any
}

// readWindow opens the window route with one bearer token.
func readWindow(t *testing.T, server *httptest.Server, token string) windowAnswer {
	t.Helper()
	request, err := http.NewRequest(http.MethodGet, server.URL+"/files/window", nil)
	if err != nil {
		t.Fatalf("build the window read: %v", err)
	}
	request.Header.Set("Authorization", "Bearer "+token)
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatalf("read the window: %v", err)
	}
	defer response.Body.Close()
	decoded := map[string]any{}
	if err := json.NewDecoder(response.Body).Decode(&decoded); err != nil {
		t.Fatalf("decode the window answer: %v", err)
	}
	return windowAnswer{status: response.StatusCode, body: decoded}
}

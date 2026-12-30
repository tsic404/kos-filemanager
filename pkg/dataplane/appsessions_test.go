package dataplane_test

import (
	"context"
	"errors"
	"testing"

	"github.com/tsic404/kos-dashboard/pkg/apphost"

	"github.com/tsic404/kos-filemanager/pkg/dataplane"
)

// TestAppHost__mapsAClosedWindowTokenToInvalid pins the in-process adapter's
// refusal classification: a token the window host revoked (closed window,
// logout, uninstall) is an authoritative rejection and must reach the handler
// as a token refusal, not as an unavailable verification channel (KOSD-C-75).
func TestAppHost__mapsAClosedWindowTokenToInvalid(t *testing.T) {
	host := apphost.New(apphost.Config{})
	_, err := (dataplane.AppHost{Host: host}).Authenticate(context.Background(), "closed-window-token")
	if !errors.Is(err, dataplane.ErrTokenInvalid) {
		t.Fatalf("closed window token = %v, want ErrTokenInvalid", err)
	}
	if errors.Is(err, dataplane.ErrVerifyUnavailable) {
		t.Fatalf("closed window token = %v, must not be ErrVerifyUnavailable", err)
	}
}

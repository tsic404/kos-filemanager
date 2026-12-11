// Package ownershiptransfer checks FILE-TC-8: after the global Owner transfers a
// volume, the former owner's window no longer lists it, the new owner's window
// lists it and serves its content, and the former owner is refused the volume
// itself (FILE-AC-1, FILE-C-1, KOSD-C-60).
package ownershiptransfer

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/tsic404/kosd/pkg/write"
	"github.com/tsic404/kosd/tests/acceptance/harness"

	"github.com/tsic404/kos-filemanager/pkg/dataplane"
	"github.com/tsic404/kos-filemanager/tests/integration/fixtures"
)

func TestWindowScope__followsOwnershipTransfer(t *testing.T) {
	system := fixtures.Start(t)
	system.Account(t, fixtures.MemberOne, fixtures.MemberOnePass, write.RoleMember)
	system.Account(t, fixtures.MemberTwo, fixtures.MemberTwoPass, write.RoleMember)
	system.CreateVolume(t, "alice-data", fixtures.MemberOne, "Bound")
	system.CreateVolume(t, "bob-data", fixtures.MemberTwo, "Bound")

	// The transferred volume holds a known entry before the transfer, so the new
	// owner's browse must return it: a 200 status alone does not prove the
	// content is served.
	transferred := system.VolumeDir(t, harness.Namespace, "alice-data")
	if err := os.WriteFile(filepath.Join(transferred, "sample.txt"), []byte("alice-sample\n"), 0o644); err != nil {
		t.Fatalf("write the transferred volume's sample: %v", err)
	}

	aliceWindow := system.OpenWindow(t, fixtures.MemberOne)
	bobWindow := system.OpenWindow(t, fixtures.MemberTwo)
	requireNames(t, system, aliceWindow.Token, "alice-data")
	requireNames(t, system, bobWindow.Token, "bob-data")

	// Before the transfer the volume answers its owner and refuses the other
	// account.
	requireEntries(t, system, aliceWindow.Token, http.StatusOK, "sample.txt")
	requireEntries(t, system, bobWindow.Token, http.StatusForbidden)

	// The global Owner moves alice's volume to bob.
	system.TransferVolume(t, system.OwnerToken, "alice-data", fixtures.MemberTwo)

	// Both accounts reopen their windows: the transfer is visible to each.
	system.CloseWindow(t, fixtures.MemberOne, aliceWindow)
	system.CloseWindow(t, fixtures.MemberTwo, bobWindow)
	aliceWindow = system.OpenWindow(t, fixtures.MemberOne)
	bobWindow = system.OpenWindow(t, fixtures.MemberTwo)
	requireNames(t, system, aliceWindow.Token)
	requireNames(t, system, bobWindow.Token, "alice-data", "bob-data")

	// The new owner reads the volume's own entries and sample bytes.
	requireEntries(t, system, bobWindow.Token, http.StatusOK, "sample.txt")
	status, body := system.DataPlane(t, http.MethodGet,
		"/files/volumes/"+harness.Namespace+"/alice-data/preview?path=sample.txt",
		fixtures.Bearer(bobWindow.Token))
	if status != http.StatusOK {
		t.Fatalf("new owner preview = %d %v, want 200", status, body)
	}
	if content, _ := body["content"].(string); content != "alice-sample\n" {
		t.Fatalf("new owner preview = %q, want the transferred sample's bytes", content)
	}

	// The former owner can neither list nor read the volume it no longer owns.
	for _, route := range []string{"/entries", "/preview?path=sample.txt"} {
		status, body := system.DataPlane(t, http.MethodGet,
			"/files/volumes/"+harness.Namespace+"/alice-data"+route, fixtures.Bearer(aliceWindow.Token))
		if status != http.StatusForbidden {
			t.Fatalf("former owner %s = %d %v, want 403", route, status, body)
		}
		if code := fixtures.ErrorCode(t, body); code != dataplane.CodeVolumeUnauthorized {
			t.Fatalf("former owner %s code = %q, want %q", route, code, dataplane.CodeVolumeUnauthorized)
		}
	}
}

// requireEntries reads one volume's listing and checks its status and names.
func requireEntries(t *testing.T, system *fixtures.Case, token string, wantStatus int, want ...string) {
	t.Helper()
	status, body := system.DataPlane(t, http.MethodGet,
		"/files/volumes/"+harness.Namespace+"/alice-data/entries", fixtures.Bearer(token))
	if status != wantStatus {
		t.Fatalf("alice-data listing = %d %v, want %d", status, body, wantStatus)
	}
	if wantStatus != http.StatusOK {
		if code := fixtures.ErrorCode(t, body); code != dataplane.CodeVolumeUnauthorized {
			t.Fatalf("listing refusal code = %q, want %q", code, dataplane.CodeVolumeUnauthorized)
		}
		return
	}
	names := fixtures.EntryNames(t, body)
	if len(names) != len(want) {
		t.Fatalf("alice-data listing = %v, want %v", names, want)
	}
	for index, name := range names {
		if name != want[index] {
			t.Fatalf("alice-data listing = %v, want %v", names, want)
		}
	}
}

// requireNames asserts one window's volume list names exactly these volumes.
func requireNames(t *testing.T, system *fixtures.Case, token string, want ...string) {
	t.Helper()
	status, body := system.DataPlane(t, http.MethodGet, "/files/window", fixtures.Bearer(token))
	if status != http.StatusOK {
		t.Fatalf("window = %d %v, want 200", status, body)
	}
	names := fixtures.VolumeNames(t, body)
	if len(names) != len(want) {
		t.Fatalf("window lists %v, want %v", names, want)
	}
	for index, name := range names {
		if name != want[index] {
			t.Fatalf("window lists %v, want %v", names, want)
		}
	}
}

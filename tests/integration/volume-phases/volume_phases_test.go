// Package volumephases checks FILE-TC-3: the three volume phases are distinguishable
// in the window, a Pending and a Lost volume are refused with a reason that
// names the state, and a volume that recovers is usable on the next request
// without reopening the window (FILE-AC-2, FILE-C-2, KOSD-C-38).
//
// The phase transitions themselves belong to the volume reconciler (KOSD-C-38);
// the case writes the status that reconciler publishes and asserts only that
// this product reflects it.
package volumephases

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	volumeapi "github.com/tsic404/kosd/pkg/volume"
	"github.com/tsic404/kosd/pkg/write"
	"github.com/tsic404/kosd/tests/acceptance/harness"

	"github.com/tsic404/kos-filemanager/pkg/dataplane"
	"github.com/tsic404/kos-filemanager/tests/integration/fixtures"
)

func TestVolumePhases__showEachPhaseAndARecoveredVolumeServes(t *testing.T) {
	system := fixtures.Start(t)
	system.Account(t, fixtures.MemberOne, fixtures.MemberOnePass, write.RoleMember)
	system.CreateVolume(t, "bound-data", fixtures.MemberOne, volumeapi.PhaseBound)
	system.CreateVolume(t, "pending-data", fixtures.MemberOne, volumeapi.PhasePending)
	system.CreateVolume(t, "lost-data", fixtures.MemberOne, volumeapi.PhaseLost)
	system.SetVolumeStatus(t, "lost-data", volumeapi.PhaseLost, "node-loss")

	window := system.OpenWindow(t, fixtures.MemberOne)
	status, body := system.DataPlane(t, http.MethodGet, "/files/window", fixtures.Bearer(window.Token))
	if status != http.StatusOK {
		t.Fatalf("window = %d %v, want 200", status, body)
	}
	byName := map[string]map[string]any{}
	for _, entry := range fixtures.VolumeEntries(t, body) {
		byName[entry["name"].(string)] = entry
	}
	if len(byName) != 3 {
		t.Fatalf("window lists %d volumes, want all three phases visible: %v", len(byName), body)
	}
	if phase, _ := byName["bound-data"]["phase"].(string); phase != volumeapi.PhaseBound {
		t.Fatalf("bound phase = %q, want %q", phase, volumeapi.PhaseBound)
	}
	if phase, _ := byName["pending-data"]["phase"].(string); phase != volumeapi.PhasePending {
		t.Fatalf("pending phase = %q, want %q", phase, volumeapi.PhasePending)
	}
	if phase, _ := byName["lost-data"]["phase"].(string); phase != volumeapi.PhaseLost {
		t.Fatalf("lost phase = %q, want %q", phase, volumeapi.PhaseLost)
	}
	if canBrowse, _ := byName["bound-data"]["canBrowse"].(bool); !canBrowse {
		t.Fatalf("bound volume = %v, want it browsable", byName["bound-data"])
	}

	// Both unavailable states are refused with a reason that names the state.
	for name, want := range map[string]string{"pending-data": "绑定", "lost-data": "丢失"} {
		status, body := system.DataPlane(t, http.MethodGet, "/files/volumes/"+harness.Namespace+"/"+name,
			fixtures.Bearer(window.Token))
		if status != http.StatusConflict {
			t.Fatalf("%s browse = %d %v, want 409", name, status, body)
		}
		if code := fixtures.ErrorCode(t, body); code != dataplane.CodeVolumeUnavailable {
			t.Fatalf("%s refusal code = %q, want %q", name, code, dataplane.CodeVolumeUnavailable)
		}
		if reason := fixtures.ErrorMessage(t, body); !strings.Contains(reason, want) {
			t.Fatalf("%s refusal reason = %q, want it to name %q", name, reason, want)
		}
	}

	// The volume recovers; the same window and token read its own directory on
	// the next request. The volume holds a known entry, so a status that turns
	// Bound while the directory handling is broken still fails here.
	root := system.VolumeDir(t, harness.Namespace, "pending-data")
	if err := os.WriteFile(filepath.Join(root, "kept.txt"), []byte("kept-content\n"), 0o644); err != nil {
		t.Fatalf("write the volume's sample: %v", err)
	}
	system.SetVolumeStatus(t, "pending-data", volumeapi.PhaseBound, "")
	status, body = system.DataPlane(t, http.MethodGet, "/files/window", fixtures.Bearer(window.Token))
	if status != http.StatusOK {
		t.Fatalf("window after recovery = %d %v, want 200", status, body)
	}
	recovered := false
	for _, entry := range fixtures.VolumeEntries(t, body) {
		if entry["name"] != "pending-data" {
			continue
		}
		recovered = true
		if canBrowse, _ := entry["canBrowse"].(bool); !canBrowse {
			t.Fatalf("recovered volume = %v, want it browsable without reopening", entry)
		}
	}
	if !recovered {
		t.Fatalf("window after recovery does not list pending-data: %v", body)
	}
	status, body = system.DataPlane(t, http.MethodGet,
		"/files/volumes/"+harness.Namespace+"/pending-data/entries", fixtures.Bearer(window.Token))
	if status != http.StatusOK {
		t.Fatalf("listing after recovery = %d %v, want 200", status, body)
	}
	if names := fixtures.EntryNames(t, body); len(names) != 1 || names[0] != "kept.txt" {
		t.Fatalf("listing after recovery = %v, want the directory's kept.txt", names)
	}
	status, body = system.DataPlane(t, http.MethodGet,
		"/files/volumes/"+harness.Namespace+"/pending-data/preview?path=kept.txt", fixtures.Bearer(window.Token))
	if status != http.StatusOK {
		t.Fatalf("preview after recovery = %d %v, want 200", status, body)
	}
	if content, _ := body["content"].(string); content != "kept-content\n" {
		t.Fatalf("preview after recovery = %q, want the file's own bytes", content)
	}
}

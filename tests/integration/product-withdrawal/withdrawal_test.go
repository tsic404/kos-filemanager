// Package productwithdrawal checks the part of FILE-AC-7 / FILE-TC-10 this
// repository can observe with its own fixtures: with a peer program installed
// beside the file manager, a Bound volume's sample stays readable to its owner
// under the same volume identity after that peer is withdrawn through the
// framework's install pass, and another account gains neither the listing nor
// the bytes (FILE-AC-7, FILE-C-7, KOSD-F-5).
package productwithdrawal

// The framework does not bind volumes to programs, so this case does not claim
// the withdrawn peer used the volume. What it drives is the one removal path
// this repository can reach — deleting the peer's component and running the
// install pass — and what it observes is the file manager's own answer
// afterwards: the owner reopens the file window, finds the same Bound volume
// there, and reads the same sample; the other account sees neither. The real
// App Store withdrawal, relogin and dual-account read are FILE-TC-10 and the
// frozen verification/uat.md:43 runtime acceptance, listed as pending in
// TESTING.md rather than claimed here.

import (
	"bytes"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/tsic404/kosd/pkg/extension"
	volumeapi "github.com/tsic404/kosd/pkg/volume"
	"github.com/tsic404/kosd/pkg/write"
	"github.com/tsic404/kosd/tests/acceptance/harness"

	"github.com/tsic404/kos-filemanager/pkg/product"
	"github.com/tsic404/kos-filemanager/tests/integration/fixtures"
)

// peerProgram is a second system component installed beside the file manager.
// It declares no volume, no page and no preference of this product, so the case
// claims only that a peer was installed and later withdrawn.
func peerProgram() extension.Declaration {
	return extension.Declaration{
		Identifier:       fixtures.ThirdPartyComponent,
		Version:          "1.0.0",
		FrameworkVersion: ">=1.0 <2.0",
	}
}

// TestFileWindow__findsTheSameVolumeAndSampleAfterAPeerWithdrawal checks that a
// peer's withdrawal leaves the owner's file window listing the same Bound
// volume and reading the same sample, while the other account is refused.
func TestFileWindow__findsTheSameVolumeAndSampleAfterAPeerWithdrawal(t *testing.T) {
	system := fixtures.Start(t)
	system.Account(t, fixtures.MemberOne, fixtures.MemberOnePass, write.RoleMember)
	system.Account(t, fixtures.MemberTwo, fixtures.MemberTwoPass, write.RoleMember)
	system.CreateVolume(t, "bound-data", fixtures.MemberOne, volumeapi.PhaseBound)

	root := system.VolumeDir(t, harness.Namespace, "bound-data")
	sample := []byte("sample-before-withdrawal\n")
	path := filepath.Join(root, "sample.txt")
	if err := os.WriteFile(path, sample, 0o644); err != nil {
		t.Fatalf("write the sample: %v", err)
	}
	modified := time.Date(2026, 4, 4, 8, 0, 0, 0, time.UTC)
	if err := os.Chtimes(path, modified, modified); err != nil {
		t.Fatalf("set the sample's modification time: %v", err)
	}
	identity := string(system.Cluster.Get(t, "v1beta1", "Volume", "bound-data").GetUID())

	// A peer program is installed through the same install pass and later
	// withdrawn, so the withdrawal runs the pass a deployment would run.
	peer := system.Cluster.InstallPackageWith(t, fixtures.ThirdPartyComponent,
		peerProgram(), system.Artifacts, system.Accounts.Service)
	system.Registry.Publish(peer.Registry())

	aliceWindow := system.OpenWindow(t, fixtures.MemberOne)
	bobWindow := system.OpenWindow(t, fixtures.MemberTwo)
	requireWindowVolume(t, system, aliceWindow.Token, true)
	requireSample(t, system, aliceWindow.Token, sample)

	system.Cluster.DeleteComponent(t, fixtures.ThirdPartyComponent)
	withdrawn := system.Cluster.ExtensionStateWith(t, system.Artifacts, system.Accounts.Service)
	system.Registry.Publish(withdrawn.Registry())

	// The withdrawal removes the peer, not this product, and leaves the volume
	// object's identity and owner where they were.
	if _, found := withdrawn.Component(fixtures.ThirdPartyComponent); found {
		t.Fatalf("the withdrawn peer is still in the install pass")
	}
	if component, found := withdrawn.Component(product.Identifier); !found || component.Phase != extension.PhaseReady {
		t.Fatalf("this product after the peer's withdrawal = %+v (found %v), want it Ready", component, found)
	}
	volumeAfter := system.Cluster.Get(t, "v1beta1", "Volume", "bound-data")
	if got := string(volumeAfter.GetUID()); got != identity {
		t.Fatalf("volume identity after the withdrawal = %q, want the original %q", got, identity)
	}
	if owner, _, _ := unstructured.NestedString(volumeAfter.Object, "spec", "owner"); owner != fixtures.MemberOne {
		t.Fatalf("volume owner after the withdrawal = %q, want %q", owner, fixtures.MemberOne)
	}

	// The owner reopens the file window and has to find the same Bound volume
	// there before reading it: a window that dropped the volume fails here even
	// if the known path still answers.
	system.CloseWindow(t, fixtures.MemberOne, aliceWindow)
	aliceWindow = system.OpenWindow(t, fixtures.MemberOne)
	requireWindowVolume(t, system, aliceWindow.Token, true)
	requireSample(t, system, aliceWindow.Token, sample)

	after, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat the sample after the withdrawal: %v", err)
	}
	if !after.ModTime().Equal(modified) {
		t.Fatalf("sample modification time after the withdrawal = %s, want %s", after.ModTime(), modified)
	}
	if onDisk, _ := os.ReadFile(path); !bytes.Equal(onDisk, sample) {
		t.Fatalf("sample bytes after the withdrawal = %q, want the original", onDisk)
	}

	// The other account's window never lists the volume, and asking for it
	// directly is refused by ownership.
	requireWindowVolume(t, system, bobWindow.Token, false)
	for _, route := range []string{"/entries", "/preview?path=sample.txt"} {
		status, body := system.DataPlane(t, http.MethodGet,
			"/files/volumes/"+harness.Namespace+"/bound-data"+route, fixtures.Bearer(bobWindow.Token))
		if status != http.StatusForbidden {
			t.Fatalf("other account %s = %d %v, want 403", route, status, body)
		}
		if code := fixtures.ErrorCode(t, body); code != "volume_unauthorized" {
			t.Fatalf("other account %s code = %q, want volume_unauthorized", route, code)
		}
	}
}

// requireWindowVolume asserts whether one window lists bound-data, and that a
// listed volume is browsable.
func requireWindowVolume(t *testing.T, system *fixtures.Case, token string, listed bool) {
	t.Helper()
	status, body := system.DataPlane(t, http.MethodGet, "/files/window", fixtures.Bearer(token))
	if status != http.StatusOK {
		t.Fatalf("window = %d %v, want 200", status, body)
	}
	found := false
	for _, entry := range fixtures.VolumeEntries(t, body) {
		if entry["name"] != "bound-data" {
			continue
		}
		found = true
		if canBrowse, _ := entry["canBrowse"].(bool); !canBrowse {
			t.Fatalf("bound-data in the window = %v, want it browsable", entry)
		}
	}
	if found != listed {
		t.Fatalf("window lists bound-data = %v, want %v: %v", found, listed, body)
	}
}

// requireSample reads the volume's listing and the sample's preview with one
// token, asserting the listing names the sample and the preview carries its
// exact bytes.
func requireSample(t *testing.T, system *fixtures.Case, token string, sample []byte) {
	t.Helper()
	status, body := system.DataPlane(t, http.MethodGet,
		"/files/volumes/"+harness.Namespace+"/bound-data/entries", fixtures.Bearer(token))
	if status != http.StatusOK {
		t.Fatalf("listing = %d %v, want 200", status, body)
	}
	if names := fixtures.EntryNames(t, body); len(names) != 1 || names[0] != "sample.txt" {
		t.Fatalf("listing = %v, want the volume's sample.txt", names)
	}
	status, body = system.DataPlane(t, http.MethodGet,
		"/files/volumes/"+harness.Namespace+"/bound-data/preview?path=sample.txt", fixtures.Bearer(token))
	if status != http.StatusOK {
		t.Fatalf("preview = %d %v, want 200", status, body)
	}
	if content, _ := body["content"].(string); content != string(sample) {
		t.Fatalf("preview = %q, want the sample's own bytes", content)
	}
}

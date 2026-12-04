// Package filetc9 checks FILE-TC-9 from the data-plane side: the window lists
// only the account's own volumes, an unbound volume is visible with the reason
// it cannot be opened, another account's volume never appears, a subdirectory
// is browsed by its path with the attributes the window shows, an unsupported
// file is refused with a reason and no download, and a cancelled upload leaves
// no half file at its target (FILE-AC-6, FILE-C-6, FILE-C-1, FILE-C-3,
// FILE-C-4).
//
// The files are written straight into the directories this host serves for the
// volumes, so the case observes what a mounted volume would present.
package filetc9

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	volumeapi "github.com/tsic404/kosd/pkg/volume"
	"github.com/tsic404/kosd/pkg/write"
	"github.com/tsic404/kosd/tests/acceptance/harness"

	"github.com/tsic404/kos-filemanager/pkg/dataplane"
	"github.com/tsic404/kos-filemanager/tests/acceptance/fixtures"
)

// modified is the modification time the case writes on the files it lists and
// previews, so the answers are compared with an exact instant.
var modified = time.Date(2026, 4, 3, 10, 15, 0, 0, time.UTC)

// TestTC9WindowShowsOwnVolumesAndUnboundReason opens one window per account.
// Each window carries the account's own bound and unbound volumes, the unbound
// one with the reason it cannot be browsed, and never the other account's
// volume; a direct request for that other volume is refused (FILE-AC-6,
// FILE-C-1, FILE-C-2).
func TestTC9WindowShowsOwnVolumesAndUnboundReason(t *testing.T) {
	system := fixtures.Start(t)
	system.Account(t, fixtures.MemberOne, fixtures.MemberOnePass, write.RoleMember)
	system.Account(t, fixtures.MemberTwo, fixtures.MemberTwoPass, write.RoleMember)
	system.CreateVolume(t, "personal", fixtures.MemberOne, volumeapi.PhaseBound)
	system.CreateVolume(t, "not-yet-bound", fixtures.MemberOne, volumeapi.PhasePending)
	system.CreateVolume(t, "bob-data", fixtures.MemberTwo, volumeapi.PhaseBound)

	window := system.OpenWindow(t, fixtures.MemberOne)
	status, body := system.DataPlane(t, http.MethodGet, "/files/window", fixtures.Bearer(window.Token))
	if status != http.StatusOK {
		t.Fatalf("window = %d %v, want 200", status, body)
	}
	byName := volumesByName(t, body)
	if _, leaked := byName["bob-data"]; leaked {
		t.Fatalf("window lists another account's volume: %v", namesOfVolumes(byName))
	}
	if len(byName) != 2 {
		t.Fatalf("window lists %v, want the account's two own volumes", namesOfVolumes(byName))
	}
	if canBrowse, _ := byName["personal"]["canBrowse"].(bool); !canBrowse {
		t.Fatalf("bound volume = %v, want it browsable", byName["personal"])
	}
	unbound, found := byName["not-yet-bound"]
	if !found {
		t.Fatalf("window lists %v, want the unbound volume visible with its reason", namesOfVolumes(byName))
	}
	if canBrowse, _ := unbound["canBrowse"].(bool); canBrowse {
		t.Fatalf("unbound volume = %v, want it not browsable", unbound)
	}
	if reason, _ := unbound["reason"].(string); !strings.Contains(reason, "绑定") {
		t.Fatalf("unbound volume reason = %q, want it to name the missing binding", reason)
	}

	// Opening the unbound volume is refused with the same reason the window
	// showed, not an empty directory.
	status, body = system.DataPlane(t, http.MethodGet,
		"/files/volumes/"+harness.Namespace+"/not-yet-bound", fixtures.Bearer(window.Token))
	if status != http.StatusConflict {
		t.Fatalf("browse the unbound volume = %d %v, want 409", status, body)
	}
	if code := fixtures.ErrorCode(t, body); code != dataplane.CodeVolumeUnavailable {
		t.Fatalf("unbound browse code = %q, want %q", code, dataplane.CodeVolumeUnavailable)
	}
	if reason := fixtures.ErrorMessage(t, body); !strings.Contains(reason, "绑定") {
		t.Fatalf("unbound browse reason = %q, want it to name the missing binding", reason)
	}

	// The other account's volume is refused at the data plane as well.
	status, body = system.DataPlane(t, http.MethodGet,
		"/files/volumes/"+harness.Namespace+"/bob-data", fixtures.Bearer(window.Token))
	if status != http.StatusForbidden {
		t.Fatalf("browse another account's volume = %d %v, want 403", status, body)
	}
	if code := fixtures.ErrorCode(t, body); code != dataplane.CodeVolumeUnauthorized {
		t.Fatalf("foreign volume code = %q, want %q", code, dataplane.CodeVolumeUnauthorized)
	}

	// The second account's own window lists its volume and neither of the
	// first account's volumes.
	other := system.OpenWindow(t, fixtures.MemberTwo)
	status, body = system.DataPlane(t, http.MethodGet, "/files/window", fixtures.Bearer(other.Token))
	if status != http.StatusOK {
		t.Fatalf("second window = %d %v, want 200", status, body)
	}
	otherNames := fixtures.VolumeNames(t, body)
	if len(otherNames) != 1 || otherNames[0] != "bob-data" {
		t.Fatalf("second window lists %v, want only bob-data", otherNames)
	}
}

// TestTC9SubdirectoryAttributesAndUnsupportedPreview browses one subdirectory
// by its path, checks that every entry carries the attributes the window shows,
// previews a supported file below the same path, and asks for an unsupported
// one: the refusal names the file and the supported types, carries no download,
// and leaves the file's own bytes and time untouched (FILE-AC-6, FILE-C-3).
func TestTC9SubdirectoryAttributesAndUnsupportedPreview(t *testing.T) {
	system := fixtures.Start(t)
	system.Account(t, fixtures.MemberOne, fixtures.MemberOnePass, write.RoleMember)
	system.CreateVolume(t, "personal", fixtures.MemberOne, volumeapi.PhaseBound)
	root := system.VolumeDir(t, harness.Namespace, "personal")
	docs := filepath.Join(root, "docs")
	mustMkdir(t, docs)

	textContent := "第一层目录里的说明\nsecond line\n"
	textPath := filepath.Join(docs, "notes.txt")
	writeFile(t, textPath, []byte(textContent))
	setModified(t, textPath, modified)

	zipContent := []byte("PK\x03\x04\x14\x00binary-body-not-for-preview")
	zipPath := filepath.Join(docs, "archive.zip")
	writeFile(t, zipPath, zipContent)
	setModified(t, zipPath, modified)

	window := system.OpenWindow(t, fixtures.MemberOne)

	status, body := system.DataPlane(t, http.MethodGet,
		entriesPath(harness.Namespace, "personal", "docs"), fixtures.Bearer(window.Token))
	if status != http.StatusOK {
		t.Fatalf("browse docs = %d %v, want 200", status, body)
	}
	if path, _ := body["path"].(string); path != "docs" {
		t.Fatalf("listing path = %q, want the browsed subdirectory docs", path)
	}
	entries := entriesByName(t, body)
	if len(entries) != 2 {
		t.Fatalf("docs lists %v, want the two files", namesOfEntries(entries))
	}
	for name, wantSize := range map[string]int{"notes.txt": len(textContent), "archive.zip": len(zipContent)} {
		entry, found := entries[name]
		if !found {
			t.Fatalf("docs lists %v, want %s", namesOfEntries(entries), name)
		}
		if kind, _ := entry["kind"].(string); kind != dataplane.KindFile {
			t.Fatalf("%s kind = %v, want %q", name, entry["kind"], dataplane.KindFile)
		}
		if size, _ := entry["size"].(float64); int(size) != wantSize {
			t.Fatalf("%s size = %v, want %d", name, entry["size"], wantSize)
		}
		if got := timeOf(t, entry); !got.Equal(modified) {
			t.Fatalf("%s modifiedAt = %s, want %s", name, got, modified)
		}
	}

	// A supported file is previewed at the same subdirectory path the listing
	// reported.
	status, body = system.DataPlane(t, http.MethodGet,
		previewPath(harness.Namespace, "personal", "docs/notes.txt"), fixtures.Bearer(window.Token))
	if status != http.StatusOK {
		t.Fatalf("preview docs/notes.txt = %d %v, want 200", status, body)
	}
	if path, _ := body["path"].(string); path != "docs/notes.txt" {
		t.Fatalf("preview path = %q, want docs/notes.txt", path)
	}
	if kind, _ := body["kind"].(string); kind != dataplane.PreviewText {
		t.Fatalf("notes.txt kind = %v, want %q", body["kind"], dataplane.PreviewText)
	}
	if content, _ := body["content"].(string); content != textContent {
		t.Fatalf("notes.txt content = %q, want the file's own text %q", content, textContent)
	}

	// The unsupported file is refused with the reason, not rendered as a blank
	// page and not served as a download.
	status, headers, refused := system.DataPlaneResponse(t, http.MethodGet,
		previewPath(harness.Namespace, "personal", "docs/archive.zip"), fixtures.Bearer(window.Token))
	if status != http.StatusUnsupportedMediaType {
		t.Fatalf("preview docs/archive.zip = %d %v, want 415", status, refused)
	}
	if code := fixtures.ErrorCode(t, refused); code != dataplane.CodePreviewUnsupported {
		t.Fatalf("unsupported preview code = %q, want %q", code, dataplane.CodePreviewUnsupported)
	}
	reason := fixtures.ErrorMessage(t, refused)
	if !strings.Contains(reason, "archive.zip") || !strings.Contains(reason, "仅支持文本与图片") {
		t.Fatalf("unsupported preview reason = %q, want it to name the file and the supported types", reason)
	}
	if disposition := headers.Get("Content-Disposition"); disposition != "" {
		t.Fatalf("unsupported preview carries a download disposition %q, want none", disposition)
	}
	if _, served := refused["content"]; served {
		t.Fatalf("unsupported preview carries content: %v", refused)
	}

	// Previewing changed neither file.
	assertContent(t, textPath, textContent)
	assertContent(t, zipPath, string(zipContent))
	if info, err := os.Stat(zipPath); err != nil {
		t.Fatalf("stat archive.zip: %v", err)
	} else if !info.ModTime().Equal(modified) {
		t.Fatalf("archive.zip modifiedAt = %s after the refused preview, want %s", info.ModTime(), modified)
	}
}

// TestTC9CancelledUploadLeavesTargetEmpty uploads into the same subdirectory,
// reads the progress mid-transfer, cancels, and checks that the transfer's
// answer is cancelled and the target directory holds no file and no staged
// bytes (FILE-AC-6, FILE-C-4).
func TestTC9CancelledUploadLeavesTargetEmpty(t *testing.T) {
	system := fixtures.Start(t)
	system.Account(t, fixtures.MemberOne, fixtures.MemberOnePass, write.RoleMember)
	system.CreateVolume(t, "personal", fixtures.MemberOne, volumeapi.PhaseBound)
	root := system.VolumeDir(t, harness.Namespace, "personal")
	docs := filepath.Join(root, "docs")
	mustMkdir(t, docs)
	writeFile(t, filepath.Join(docs, "seed.txt"), []byte("seed\n"))

	window := system.OpenWindow(t, fixtures.MemberOne)
	source := strings.Repeat("x", 4096)

	request, err := json.Marshal(map[string]any{
		"path": "docs", "name": "report.bin", "size": len(source),
	})
	if err != nil {
		t.Fatalf("encode the upload request: %v", err)
	}
	status, opened := system.DataPlaneSend(t, http.MethodPost,
		transfersPath(harness.Namespace, "personal"), fixtures.Bearer(window.Token), string(request))
	if status != http.StatusCreated {
		t.Fatalf("open the upload = %d %v, want 201", status, opened)
	}
	id, _ := opened["id"].(string)
	if id == "" {
		t.Fatalf("opened transfer carries no identity: %v", opened)
	}
	if target, _ := opened["target"].(string); target != "docs/report.bin" {
		t.Fatalf("upload target = %q, want docs/report.bin", target)
	}

	status, partial := system.DataPlaneSend(t, http.MethodPut, contentPath(harness.Namespace, "personal", id),
		fixtures.Bearer(window.Token), source[:1024])
	if status != http.StatusAccepted {
		t.Fatalf("partial upload = %d %v, want 202", status, partial)
	}
	if received, _ := partial["received"].(float64); int(received) != 1024 {
		t.Fatalf("running progress = %v, want 1024", partial["received"])
	}

	status, cancelled := system.DataPlane(t, http.MethodDelete,
		transferPath(harness.Namespace, "personal", id), fixtures.Bearer(window.Token))
	if status != http.StatusOK {
		t.Fatalf("cancel the upload = %d %v, want 200", status, cancelled)
	}
	if state, _ := cancelled["state"].(string); state != dataplane.TransferStateCancelled {
		t.Fatalf("cancelled state = %v, want %q", cancelled["state"], dataplane.TransferStateCancelled)
	}

	// The target name never appeared, and the staging area kept no bytes.
	if _, err := os.Stat(filepath.Join(docs, "report.bin")); !os.IsNotExist(err) {
		t.Fatalf("docs/report.bin exists after the cancellation: %v", err)
	}
	assertStagingEmpty(t, root)

	// The subdirectory still lists exactly its own content.
	status, body := system.DataPlane(t, http.MethodGet,
		entriesPath(harness.Namespace, "personal", "docs"), fixtures.Bearer(window.Token))
	if status != http.StatusOK {
		t.Fatalf("browse docs after the cancellation = %d %v, want 200", status, body)
	}
	if names := namesOfListing(t, body); len(names) != 1 || names[0] != "seed.txt" {
		t.Fatalf("docs lists %v after the cancellation, want only seed.txt", names)
	}
}

// entriesPath names one directory read of one volume, with an optional path
// below its root.
func entriesPath(namespace, name, path string) string {
	address := "/files/volumes/" + namespace + "/" + name + "/entries"
	if path != "" {
		address += "?path=" + path
	}
	return address
}

// previewPath names one preview of one file below a volume root.
func previewPath(namespace, name, path string) string {
	return "/files/volumes/" + namespace + "/" + name + "/preview?path=" + path
}

// transfersPath is the session collection of one volume.
func transfersPath(namespace, name string) string {
	return "/files/volumes/" + namespace + "/" + name + "/transfers"
}

// transferPath is one session of one volume.
func transferPath(namespace, name, id string) string {
	return transfersPath(namespace, name) + "/" + id
}

// contentPath is the content of one session.
func contentPath(namespace, name, id string) string {
	return transferPath(namespace, name, id) + "/content"
}

// volumesByName reads one window answer's volume list keyed by name.
func volumesByName(t *testing.T, body map[string]any) map[string]map[string]any {
	t.Helper()
	byName := map[string]map[string]any{}
	for _, entry := range fixtures.VolumeEntries(t, body) {
		name, _ := entry["name"].(string)
		byName[name] = entry
	}
	return byName
}

// namesOfVolumes lists the names one window answer carries.
func namesOfVolumes(byName map[string]map[string]any) []string {
	names := make([]string, 0, len(byName))
	for name := range byName {
		names = append(names, name)
	}
	return names
}

// entriesByName reads one listing answer keyed by entry name.
func entriesByName(t *testing.T, body map[string]any) map[string]map[string]any {
	t.Helper()
	raw, ok := body["entries"].([]any)
	if !ok {
		t.Fatalf("listing carries no entries: %v", body)
	}
	byName := make(map[string]map[string]any, len(raw))
	for _, item := range raw {
		entry, ok := item.(map[string]any)
		if !ok {
			t.Fatalf("entry is not an object: %v", item)
		}
		name, _ := entry["name"].(string)
		byName[name] = entry
	}
	return byName
}

// namesOfEntries lists the names one listing answer carries.
func namesOfEntries(byName map[string]map[string]any) []string {
	names := make([]string, 0, len(byName))
	for name := range byName {
		names = append(names, name)
	}
	return names
}

// namesOfListing lists one listing answer's entry names in answer order.
func namesOfListing(t *testing.T, body map[string]any) []string {
	t.Helper()
	raw, ok := body["entries"].([]any)
	if !ok {
		t.Fatalf("listing carries no entries: %v", body)
	}
	names := make([]string, 0, len(raw))
	for _, item := range raw {
		entry, _ := item.(map[string]any)
		name, _ := entry["name"].(string)
		names = append(names, name)
	}
	return names
}

// timeOf reads one entry's modifiedAt.
func timeOf(t *testing.T, entry map[string]any) time.Time {
	t.Helper()
	raw, _ := entry["modifiedAt"].(string)
	parsed, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		t.Fatalf("entry modifiedAt = %q, want an RFC 3339 instant: %v", raw, err)
	}
	return parsed
}

// writeFile writes one file below a served volume directory.
func writeFile(t *testing.T, path string, content []byte) {
	t.Helper()
	if err := os.WriteFile(path, content, 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

// mustMkdir creates one directory below a served volume directory.
func mustMkdir(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatalf("create %s: %v", path, err)
	}
}

// setModified writes one file's modification time, so an answer is compared
// with an exact instant rather than the wall clock.
func setModified(t *testing.T, path string, at time.Time) {
	t.Helper()
	if err := os.Chtimes(path, at, at); err != nil {
		t.Fatalf("set the modification time of %s: %v", path, err)
	}
}

// assertContent checks one file's bytes on disk.
func assertContent(t *testing.T, path, want string) {
	t.Helper()
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	if string(content) != want {
		t.Fatalf("%s holds %q, want %q", path, content, want)
	}
}

// assertStagingEmpty checks that one volume's staging area holds no bytes.
func assertStagingEmpty(t *testing.T, root string) {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(root, dataplane.StagingDir))
	if os.IsNotExist(err) {
		return
	}
	if err != nil {
		t.Fatalf("read the staging area: %v", err)
	}
	if len(entries) != 0 {
		names := make([]string, 0, len(entries))
		for _, entry := range entries {
			names = append(names, entry.Name())
		}
		t.Fatalf("staging area holds %v after the cancellation, want nothing", names)
	}
}

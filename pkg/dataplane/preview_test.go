package dataplane_test

// The cases below drive FILE-C-3's read surface: a preview renders a text file
// or an image without changing it, an unsupported type answers its reason, and a
// listing reports the volume's current entries with the fields the window shows.

import (
	"bytes"
	"encoding/base64"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	volumeapi "github.com/tsic404/kosd/pkg/volume"

	"github.com/tsic404/kos-filemanager/pkg/dataplane"
)

// previewPlane builds one service over a volume this host serves.
func previewPlane(t *testing.T) (*dataPlane, string) {
	t.Helper()
	base := t.TempDir()
	root := filepath.Join(base, "team", "docs")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatalf("create the volume directory: %v", err)
	}
	source := &volumes{observed: []dataplane.ObservedVolume{
		volume("docs", account, volumeapi.PhaseBound, "node-a", clock),
	}}
	return startConfigured(t, dataplane.Config{Volumes: source,
		Roots: dataplane.DirectoryRoots{Base: base}}), root
}

// previewPath is the route one preview request addresses.
func previewPath(path string) string {
	return "/files/volumes/team/docs/preview?path=" + path
}

// TestPreview__rendersTextWithoutChangingTheFile checks the read-only promise:
// the preview carries the text, the size and the modification time, and the file
// itself is left exactly as it was (FILE-C-3).
func TestPreview__rendersTextWithoutChangingTheFile(t *testing.T) {
	plane, root := previewPlane(t)
	path := writeTree(t, root, "notes.txt", "hello preview\n")
	modified := time.Date(2026, 4, 2, 9, 30, 0, 0, time.UTC)
	if err := os.Chtimes(path, modified, modified); err != nil {
		t.Fatalf("set the modification time: %v", err)
	}

	status, body := plane.callWithToken(http.MethodGet, previewPath("notes.txt"), "alice-token")
	if status != http.StatusOK {
		t.Fatalf("preview = %d %v, want 200", status, body)
	}
	if kind, _ := body["kind"].(string); kind != dataplane.PreviewText {
		t.Fatalf("kind = %v, want %q", body["kind"], dataplane.PreviewText)
	}
	if contentType, _ := body["contentType"].(string); !strings.HasPrefix(contentType, "text/plain") {
		t.Fatalf("contentType = %v, want text/plain", body["contentType"])
	}
	if content, _ := body["content"].(string); content != "hello preview\n" {
		t.Fatalf("content = %q, want the file's text", content)
	}
	if size, _ := body["size"].(float64); int(size) != len("hello preview\n") {
		t.Fatalf("size = %v, want the file's size", body["size"])
	}
	if truncated, _ := body["truncated"].(bool); truncated {
		t.Fatalf("preview of a short file is marked truncated: %v", body)
	}
	if observedAt, _ := body["observedAt"].(string); observedAt != clock.Format(time.RFC3339Nano) {
		t.Fatalf("observedAt = %v, want this read's instant", body["observedAt"])
	}
	if got, _ := body["modifiedAt"].(string); !strings.HasPrefix(got, "2026-04-02T09:30:00") {
		t.Fatalf("modifiedAt = %v, want the file's modification time", body["modifiedAt"])
	}

	// Reading does not rewrite the file: neither its bytes nor its timestamp.
	after, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat the file after the preview: %v", err)
	}
	if !after.ModTime().Equal(modified) {
		t.Fatalf("modification time after the preview = %s, want %s", after.ModTime(), modified)
	}
	if content, _ := os.ReadFile(path); string(content) != "hello preview\n" {
		t.Fatalf("content after the preview = %q, want the file unchanged", content)
	}
}

// TestPreview__rendersAnImageAsADataURL checks the image path: the data URL
// carries exactly the file's own bytes under its own media type, and reading it
// leaves both the content and the modification time untouched (FILE-C-3).
func TestPreview__rendersAnImageAsADataURL(t *testing.T) {
	plane, root := previewPlane(t)
	png := []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDRpayload")
	path := writeTree(t, root, "photo.png", string(png))
	modified := time.Date(2026, 4, 2, 9, 30, 0, 0, time.UTC)
	if err := os.Chtimes(path, modified, modified); err != nil {
		t.Fatalf("set the modification time: %v", err)
	}

	status, body := plane.callWithToken(http.MethodGet, previewPath("photo.png"), "alice-token")
	if status != http.StatusOK {
		t.Fatalf("preview = %d %v, want 200", status, body)
	}
	if kind, _ := body["kind"].(string); kind != dataplane.PreviewImage {
		t.Fatalf("kind = %v, want %q", body["kind"], dataplane.PreviewImage)
	}
	content, _ := body["content"].(string)
	const prefix = "data:image/png;base64,"
	if !strings.HasPrefix(content, prefix) {
		t.Fatalf("content = %q, want an image data URL", content)
	}
	decoded, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(content, prefix))
	if err != nil {
		t.Fatalf("decode the image data URL: %v", err)
	}
	if !bytes.Equal(decoded, png) {
		t.Fatalf("preview carries %d bytes, want the file's own %d", len(decoded), len(png))
	}

	// Reading the image rewrites neither its bytes nor its timestamp.
	after, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat the file after the preview: %v", err)
	}
	if !after.ModTime().Equal(modified) {
		t.Fatalf("modification time after the preview = %s, want %s", after.ModTime(), modified)
	}
	if onDisk, _ := os.ReadFile(path); !bytes.Equal(onDisk, png) {
		t.Fatalf("content after the preview = %q, want the file unchanged", onDisk)
	}
}

// TestPreview__marksTextCutToTheBound checks the bound on one text preview
// (FILE-C-3): the content stops at the limit and the answer says so.
func TestPreview__marksTextCutToTheBound(t *testing.T) {
	plane, root := previewPlane(t)
	writeTree(t, root, "large.log", strings.Repeat("a", dataplane.MaxPreviewTextBytes+16))

	status, body := plane.callWithToken(http.MethodGet, previewPath("large.log"), "alice-token")
	if status != http.StatusOK {
		t.Fatalf("preview = %d %v, want 200", status, body)
	}
	if truncated, _ := body["truncated"].(bool); !truncated {
		t.Fatalf("preview of a large text file is not marked truncated: %v", body)
	}
	content, _ := body["content"].(string)
	if len(content) != dataplane.MaxPreviewTextBytes {
		t.Fatalf("content length = %d, want the bound %d", len(content), dataplane.MaxPreviewTextBytes)
	}
}

// TestPreview__refusesAnImagePastTheBound checks that an oversized image is
// refused with its reason instead of being cut (FILE-C-3).
func TestPreview__refusesAnImagePastTheBound(t *testing.T) {
	plane, root := previewPlane(t)
	writeTree(t, root, "huge.png", strings.Repeat("\x00", dataplane.MaxPreviewImageBytes+1))

	status, body := plane.callWithToken(http.MethodGet, previewPath("huge.png"), "alice-token")
	if status != http.StatusUnsupportedMediaType {
		t.Fatalf("preview of an oversized image = %d %v, want 415", status, body)
	}
	if code, _ := refusalCode(body); code != dataplane.CodePreviewUnsupported {
		t.Fatalf("code = %q, want %q", code, dataplane.CodePreviewUnsupported)
	}
	if message := nestedString(body, "error", "message"); !strings.Contains(message, "8388608 字节") {
		t.Fatalf("refusal = %q, want it to name the bound", message)
	}
}

// TestPreview__refusesATypeItCannotRender checks the unsupported answer: the
// reason names the type, and neither a blank page nor a download stands in for
// it (FILE-C-3, FILE-TC-5).
func TestPreview__refusesATypeItCannotRender(t *testing.T) {
	plane, root := previewPlane(t)
	writeTree(t, root, "blob.dat", "\x00\x01\x02binary")

	status, body := plane.callWithToken(http.MethodGet, previewPath("blob.dat"), "alice-token")
	if status != http.StatusUnsupportedMediaType {
		t.Fatalf("preview of a binary file = %d %v, want 415", status, body)
	}
	if code, _ := refusalCode(body); code != dataplane.CodePreviewUnsupported {
		t.Fatalf("code = %q, want %q", code, dataplane.CodePreviewUnsupported)
	}
	message := nestedString(body, "error", "message")
	if !strings.Contains(message, "blob.dat") || !strings.Contains(message, "仅支持文本与图片") {
		t.Fatalf("refusal = %q, want it to name the file and the supported types", message)
	}
}

// TestPreview__rendersInvalidUTF8WithReplacementCharacters checks that a text
// file the window can render is still a text file: the bytes that are not UTF-8
// are replaced instead of corrupting the answer.
func TestPreview__rendersInvalidUTF8WithReplacementCharacters(t *testing.T) {
	plane, root := previewPlane(t)
	writeTree(t, root, "legacy.txt", "ok \xff\xfe text")

	status, body := plane.callWithToken(http.MethodGet, previewPath("legacy.txt"), "alice-token")
	if status != http.StatusOK {
		t.Fatalf("preview = %d %v, want 200", status, body)
	}
	content, _ := body["content"].(string)
	if !strings.HasPrefix(content, "ok ") || !strings.Contains(content, "\uFFFD") {
		t.Fatalf("content = %q, want the invalid bytes replaced", content)
	}
}

// TestPreview__refusesPathsItCannotRead checks the paths a preview refuses
// (FILE-C-3).
func TestPreview__refusesPathsItCannotRead(t *testing.T) {
	plane, root := previewPlane(t)
	if err := os.MkdirAll(filepath.Join(root, "docs"), 0o755); err != nil {
		t.Fatalf("create docs: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(root, dataplane.StagingDir), 0o700); err != nil {
		t.Fatalf("create the staging area: %v", err)
	}
	writeTree(t, root, dataplane.StagingDir+"/abc.part", "staged")
	outside := filepath.Join(filepath.Dir(root), "outside.txt")
	if err := os.WriteFile(outside, []byte("outside"), 0o644); err != nil {
		t.Fatalf("write the outside file: %v", err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "escape.txt")); err != nil {
		t.Fatalf("create the escaping link: %v", err)
	}

	testCases := []struct {
		name   string
		path   string
		status int
		code   string
	}{
		{name: "the volume root", path: "", status: http.StatusBadRequest, code: dataplane.CodePathInvalid},
		{name: "a path that steps out", path: "../outside.txt", status: http.StatusBadRequest, code: dataplane.CodePathInvalid},
		{name: "a directory", path: "docs", status: http.StatusBadRequest, code: dataplane.CodePathInvalid},
		{name: "a missing file", path: "missing.txt", status: http.StatusNotFound, code: dataplane.CodePathNotFound},
		{name: "the staging area", path: dataplane.StagingDir + "/abc.part",
			status: http.StatusForbidden, code: dataplane.CodePathReserved},
		{name: "a link that leaves the volume", path: "escape.txt",
			status: http.StatusForbidden, code: dataplane.CodePathOutside},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			status, body := plane.callWithToken(http.MethodGet, previewPath(testCase.path), "alice-token")
			if status != testCase.status {
				t.Fatalf("%s = %d %v, want %d", testCase.name, status, body, testCase.status)
			}
			if code, _ := refusalCode(body); code != testCase.code {
				t.Fatalf("%s code = %q, want %q", testCase.name, code, testCase.code)
			}
		})
	}
}

// TestListing__reportsEveryEntryKindAndItsFields checks the listing fields and
// the entry kinds a directory can hold (FILE-C-3).
func TestListing__reportsEveryEntryKindAndItsFields(t *testing.T) {
	plane, root := previewPlane(t)
	writeTree(t, root, "alpha.txt", "alpha-content\n")
	modified := time.Date(2026, 4, 2, 9, 30, 0, 0, time.UTC)
	if err := os.Chtimes(filepath.Join(root, "alpha.txt"), modified, modified); err != nil {
		t.Fatalf("set the modification time: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(root, "docs"), 0o755); err != nil {
		t.Fatalf("create docs: %v", err)
	}
	if err := os.Symlink("alpha.txt", filepath.Join(root, "link.txt")); err != nil {
		t.Fatalf("create the symbolic link: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(root, dataplane.StagingDir), 0o700); err != nil {
		t.Fatalf("create the staging area: %v", err)
	}

	status, body := plane.callWithToken(http.MethodGet, "/files/volumes/team/docs/entries", "alice-token")
	if status != http.StatusOK {
		t.Fatalf("listing = %d %v, want 200", status, body)
	}
	byName := map[string]map[string]any{}
	raw, _ := body["entries"].([]any)
	for _, item := range raw {
		entry, _ := item.(map[string]any)
		name, _ := entry["name"].(string)
		byName[name] = entry
	}
	if len(byName) != 3 {
		t.Fatalf("listing names %v, want the three entries and no staging area", byName)
	}
	if kind, _ := byName["alpha.txt"]["kind"].(string); kind != dataplane.KindFile {
		t.Fatalf("alpha.txt kind = %v, want %q", byName["alpha.txt"]["kind"], dataplane.KindFile)
	}
	if size, _ := byName["alpha.txt"]["size"].(float64); int(size) != len("alpha-content\n") {
		t.Fatalf("alpha.txt size = %v, want the file's size", byName["alpha.txt"]["size"])
	}
	if modifiedAt, _ := byName["alpha.txt"]["modifiedAt"].(string); !strings.HasPrefix(modifiedAt, "2026-04-02T09:30:00") {
		t.Fatalf("alpha.txt modifiedAt = %v, want the file's modification time", byName["alpha.txt"]["modifiedAt"])
	}
	if kind, _ := byName["docs"]["kind"].(string); kind != dataplane.KindDirectory {
		t.Fatalf("docs kind = %v, want %q", byName["docs"]["kind"], dataplane.KindDirectory)
	}
	if size, _ := byName["docs"]["size"].(float64); size != 0 {
		t.Fatalf("docs size = %v, want no bytes for a directory", byName["docs"]["size"])
	}
	if kind, _ := byName["link.txt"]["kind"].(string); kind != dataplane.KindSymlink {
		t.Fatalf("link.txt kind = %v, want %q", byName["link.txt"]["kind"], dataplane.KindSymlink)
	}
	if limit, _ := body["limit"].(float64); int(limit) != dataplane.MaxDirectoryEntries {
		t.Fatalf("limit = %v, want %d", body["limit"], dataplane.MaxDirectoryEntries)
	}
	if total, _ := body["total"].(float64); int(total) != 3 {
		t.Fatalf("total = %v, want the three entries", body["total"])
	}
}

// TestListing__marksADirectoryCutToTheBound checks the listing bound: the answer
// carries the first names in name order, the whole count, and the marker that
// says it was cut (FILE-C-3).
func TestListing__marksADirectoryCutToTheBound(t *testing.T) {
	plane, root := previewPlane(t)
	wide := filepath.Join(root, "wide")
	if err := os.MkdirAll(wide, 0o755); err != nil {
		t.Fatalf("create the wide directory: %v", err)
	}
	total := dataplane.MaxDirectoryEntries + 2
	for index := range total {
		name := filepath.Join(wide, "entry-"+string(rune('a'+index%26))+string(rune('a'+index/26)))
		if err := os.WriteFile(name, []byte("x"), 0o644); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}

	status, body := plane.callWithToken(http.MethodGet, "/files/volumes/team/docs/entries?path=wide", "alice-token")
	if status != http.StatusOK {
		t.Fatalf("listing = %d %v, want 200", status, body)
	}
	if truncated, _ := body["truncated"].(bool); !truncated {
		t.Fatalf("listing of %d entries is not marked truncated: %v", total, body)
	}
	if total, _ := body["total"].(float64); int(total) != dataplane.MaxDirectoryEntries+2 {
		t.Fatalf("total = %v, want the whole count", body["total"])
	}
	raw, _ := body["entries"].([]any)
	if len(raw) != dataplane.MaxDirectoryEntries {
		t.Fatalf("listing carries %d entries, want the bound %d", len(raw), dataplane.MaxDirectoryEntries)
	}
}

// TestListing__refusesPathsItCannotBrowse checks the listing refusals
// (FILE-C-3, FILE-C-1, FILE-C-2).
func TestListing__refusesPathsItCannotBrowse(t *testing.T) {
	plane, root := previewPlane(t)
	writeTree(t, root, "notes.txt", "text")
	if err := os.MkdirAll(filepath.Join(root, dataplane.StagingDir), 0o700); err != nil {
		t.Fatalf("create the staging area: %v", err)
	}
	outside := filepath.Join(filepath.Dir(root), "outside")
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatalf("create the outside directory: %v", err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "escape")); err != nil {
		t.Fatalf("create the escaping link: %v", err)
	}

	testCases := []struct {
		name   string
		query  string
		status int
		code   string
	}{
		{name: "a path that steps out", query: "?path=../outside", status: http.StatusBadRequest, code: dataplane.CodePathInvalid},
		{name: "a file", query: "?path=notes.txt", status: http.StatusBadRequest, code: dataplane.CodePathInvalid},
		{name: "a missing directory", query: "?path=missing", status: http.StatusNotFound, code: dataplane.CodePathNotFound},
		{name: "the staging area", query: "?path=" + dataplane.StagingDir,
			status: http.StatusForbidden, code: dataplane.CodePathReserved},
		{name: "a link that leaves the volume", query: "?path=escape",
			status: http.StatusForbidden, code: dataplane.CodePathOutside},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			status, body := plane.callWithToken(http.MethodGet,
				"/files/volumes/team/docs/entries"+testCase.query, "alice-token")
			if status != testCase.status {
				t.Fatalf("%s = %d %v, want %d", testCase.name, status, body, testCase.status)
			}
			if code, _ := refusalCode(body); code != testCase.code {
				t.Fatalf("%s code = %q, want %q", testCase.name, code, testCase.code)
			}
		})
	}
}

// TestReads__refuseAVolumeWithoutADirectoryOnThisHost checks that a volume the
// host does not mount answers its reason instead of an empty listing (FILE-C-3).
func TestReads__refuseAVolumeWithoutADirectoryOnThisHost(t *testing.T) {
	source := &volumes{observed: []dataplane.ObservedVolume{
		volume("docs", account, volumeapi.PhaseBound, "node-a", clock),
	}}
	for _, roots := range []dataplane.VolumeRoots{
		nil,
		dataplane.DirectoryRoots{Base: ""},
		dataplane.DirectoryRoots{Base: t.TempDir()},
	} {
		plane := startConfigured(t, dataplane.Config{Volumes: source, Roots: roots})
		status, body := plane.callWithToken(http.MethodGet, "/files/volumes/team/docs/entries", "alice-token")
		if status != http.StatusServiceUnavailable {
			t.Fatalf("listing with roots %#v = %d %v, want 503", roots, status, body)
		}
		if code, _ := refusalCode(body); code != dataplane.CodeFilesUnavailable {
			t.Fatalf("code = %q, want %q", code, dataplane.CodeFilesUnavailable)
		}
	}
}

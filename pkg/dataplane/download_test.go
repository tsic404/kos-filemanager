package dataplane_test

// The cases below drive FILE-C-4's download direction: the file's bytes and its
// declared totals, and the entries this surface refuses instead of answering an
// empty stream.

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"

	volumeapi "github.com/tsic404/kosd/pkg/volume"

	"github.com/tsic404/kos-filemanager/pkg/dataplane"
)

// rawGet sends one authenticated read and returns the answer's bytes whole.
func rawGet(t *testing.T, plane *dataPlane, route string) (int, http.Header, string) {
	t.Helper()
	response := plane.do(http.MethodGet, route, nil,
		map[string]string{"Authorization": "Bearer alice-token"})
	defer response.Body.Close()
	raw, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatalf("read the answer of %s: %v", route, err)
	}
	return response.StatusCode, response.Header, string(raw)
}

// downloadPlane builds one service over a volume this host serves.
func downloadPlane(t *testing.T) (*dataPlane, string) {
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

// TestDownload__streamsTheFileWithItsDeclaredTotals checks the download path: the
// bytes are the file's own, the size is declared before the stream, and the
// answer names the attachment (FILE-C-4).
func TestDownload__streamsTheFileWithItsDeclaredTotals(t *testing.T) {
	plane, root := downloadPlane(t)
	content := "quarterly report\n"
	writeTree(t, root, "report.csv", content)

	status, headers, body := rawGet(t, plane, "/files/volumes/team/docs/download?path=report.csv")
	if status != http.StatusOK {
		t.Fatalf("download = %d %q, want 200", status, body)
	}
	if body != content {
		t.Fatalf("download body = %q, want the file's bytes", body)
	}
	if length := headers.Get("Content-Length"); length != "17" {
		t.Fatalf("Content-Length = %q, want the file's size", length)
	}
	if contentType := headers.Get("Content-Type"); !strings.HasPrefix(contentType, "text/csv") {
		t.Fatalf("Content-Type = %q, want the file's media type", contentType)
	}
	disposition := headers.Get("Content-Disposition")
	if !strings.HasPrefix(disposition, "attachment") || !strings.Contains(disposition, "report.csv") {
		t.Fatalf("Content-Disposition = %q, want an attachment naming the file", disposition)
	}
	if cache := headers.Get("Cache-Control"); cache != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", cache)
	}

	// A file without a known media type is sent as opaque bytes.
	writeTree(t, root, "blob.kos-unknown", "opaque")
	_, headers, _ = rawGet(t, plane, "/files/volumes/team/docs/download?path=blob.kos-unknown")
	if contentType := headers.Get("Content-Type"); contentType != "application/octet-stream" {
		t.Fatalf("Content-Type = %q, want application/octet-stream", contentType)
	}
}

// TestDownload__refusesPathsItCannotServe checks the paths a download refuses,
// each with the reason the window shows (FILE-C-4).
func TestDownload__refusesPathsItCannotServe(t *testing.T) {
	plane, root := downloadPlane(t)
	writeTree(t, root, "docs/inner.txt", "inner")
	if err := os.MkdirAll(filepath.Join(root, dataplane.StagingDir), 0o700); err != nil {
		t.Fatalf("create the staging area: %v", err)
	}
	writeTree(t, root, dataplane.StagingDir+"/abc.part", "staged")

	testCases := []struct {
		name   string
		path   string
		status int
		code   string
	}{
		{name: "no path", path: "", status: http.StatusBadRequest, code: dataplane.CodePathInvalid},
		{name: "an absolute path", path: "?path=/etc/passwd", status: http.StatusBadRequest, code: dataplane.CodePathInvalid},
		{name: "a path that steps out", path: "?path=../escape.txt", status: http.StatusBadRequest, code: dataplane.CodePathInvalid},
		{name: "a missing file", path: "?path=missing.txt", status: http.StatusNotFound, code: dataplane.CodePathNotFound},
		{name: "a directory", path: "?path=docs", status: http.StatusBadRequest, code: dataplane.CodePathInvalid},
		{name: "the staging area", path: "?path=" + dataplane.StagingDir + "/abc.part",
			status: http.StatusForbidden, code: dataplane.CodePathReserved},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			status, _, body := rawGet(t, plane, "/files/volumes/team/docs/download"+testCase.path)
			if status != testCase.status {
				t.Fatalf("%s = %d %q, want %d", testCase.name, status, body, testCase.status)
			}
			if !strings.Contains(body, testCase.code) {
				t.Fatalf("%s answer = %q, want the %s code", testCase.name, body, testCase.code)
			}
		})
	}
}

// TestDownload__refusesAnEntryItCannotRead checks the two filesystem answers: a
// file the process may not open, and one that is not a regular file at all
// (FILE-C-4).
func TestDownload__refusesAnEntryItCannotRead(t *testing.T) {
	plane, root := downloadPlane(t)
	writeTree(t, root, "secret.txt", "secret")
	if err := os.Chmod(filepath.Join(root, "secret.txt"), 0o000); err != nil {
		t.Fatalf("make the file unreadable: %v", err)
	}
	status, _, body := rawGet(t, plane, "/files/volumes/team/docs/download?path=secret.txt")
	if status != http.StatusForbidden {
		t.Fatalf("unreadable file = %d %q, want 403", status, body)
	}
	if !strings.Contains(body, dataplane.CodeFileUnreadable) {
		t.Fatalf("answer = %q, want %s", body, dataplane.CodeFileUnreadable)
	}
	if !strings.Contains(body, "权限不足") {
		t.Fatalf("answer = %q, want it to name the missing permission", body)
	}

	if err := unix.Mkfifo(filepath.Join(root, "pipe"), 0o644); err != nil {
		t.Fatalf("create the named pipe: %v", err)
	}
	status, _, body = rawGet(t, plane, "/files/volumes/team/docs/download?path=pipe")
	if status != http.StatusUnsupportedMediaType {
		t.Fatalf("named pipe = %d %q, want 415", status, body)
	}
	if !strings.Contains(body, dataplane.CodeDownloadUnsupported) {
		t.Fatalf("answer = %q, want %s", body, dataplane.CodeDownloadUnsupported)
	}
}

// TestDownload__refusesAVolumeItCannotOpen checks that the volume's own refusal
// answers first, so a download never starts against an unwired or unavailable
// volume (FILE-C-1, FILE-C-2).
func TestDownload__refusesAVolumeItCannotOpen(t *testing.T) {
	source := &volumes{observed: []dataplane.ObservedVolume{
		volume("docs", account, volumeapi.PhaseBound, "node-a", clock),
		volume("pending", account, volumeapi.PhasePending, "", clock),
	}}
	plane := startConfigured(t, dataplane.Config{Volumes: source})

	status, _, body := rawGet(t, plane, "/files/volumes/team/docs/download?path=report.txt")
	if status != http.StatusServiceUnavailable {
		t.Fatalf("download from an unmounted volume = %d %q, want 503", status, body)
	}
	if !strings.Contains(body, dataplane.CodeFilesUnavailable) {
		t.Fatalf("answer = %q, want %s", body, dataplane.CodeFilesUnavailable)
	}
	status, _, body = rawGet(t, plane, "/files/volumes/team/pending/download?path=report.txt")
	if status != http.StatusConflict {
		t.Fatalf("download from a pending volume = %d %q, want 409", status, body)
	}
	if !strings.Contains(body, dataplane.CodeVolumeUnavailable) {
		t.Fatalf("answer = %q, want %s", body, dataplane.CodeVolumeUnavailable)
	}
}

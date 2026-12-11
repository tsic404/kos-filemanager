package dataplane_test

// The cases below drive the transfer surface's failure paths and the two bounds
// it enforces while a session runs (FILE-C-4): a same-name file that appears
// mid-transfer, a staging area the host cannot write, and a session that has
// already settled.

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	volumeapi "github.com/tsic404/kosd/pkg/volume"

	"github.com/tsic404/kos-filemanager/pkg/dataplane"
)

// transferURL is the route one session's progress and content address.
func transferURL(id string) string {
	return "/files/volumes/team/bound/transfers/" + id
}

// transferPlane builds one service over a volume this host serves.
func transferPlane(t *testing.T) (*dataPlane, string) {
	t.Helper()
	base := t.TempDir()
	root := filepath.Join(base, "team", "bound")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatalf("create the volume directory: %v", err)
	}
	source := &volumes{observed: []dataplane.ObservedVolume{
		volume("bound", account, volumeapi.PhaseBound, "node-a", clock),
	}}
	return startConfigured(t, dataplane.Config{Volumes: source,
		Roots: dataplane.DirectoryRoots{Base: base}}), root
}

// TestUpload__settlesAZeroByteFileAtItsTargetName checks the session that needs
// no content: it completes when it opens and the target holds an empty file
// (FILE-C-4).
func TestUpload__settlesAZeroByteFileAtItsTargetName(t *testing.T) {
	plane, root := transferPlane(t)
	status, opened := openUpload(t, plane, "", "empty.txt", 0, false)
	if status != http.StatusCreated {
		t.Fatalf("open the empty upload = %d %v, want 201", status, opened)
	}
	if state, _ := opened["state"].(string); state != dataplane.TransferStateCompleted {
		t.Fatalf("state = %v, want %q", opened["state"], dataplane.TransferStateCompleted)
	}
	if received, _ := opened["received"].(float64); received != 0 {
		t.Fatalf("received = %v, want 0", opened["received"])
	}
	if _, present := opened["completedAt"]; !present {
		t.Fatalf("completed session names no completion time: %v", opened)
	}
	info, err := os.Stat(filepath.Join(root, "empty.txt"))
	if err != nil {
		t.Fatalf("stat the target: %v", err)
	}
	if info.Size() != 0 {
		t.Fatalf("target size = %d, want an empty file", info.Size())
	}
	if staged := stagedFiles(t, root); len(staged) != 0 {
		t.Fatalf("staging area holds %v after completion, want nothing", staged)
	}
}

// TestUpload__refusesAFileThatAppearedDuringTheTransfer checks the re-check a
// completed session runs: a same-name file another writer created mid-transfer
// is never replaced without confirmation (FILE-C-4).
func TestUpload__refusesAFileThatAppearedDuringTheTransfer(t *testing.T) {
	plane, root := transferPlane(t)
	content := "abcdefgh"
	status, opened := openUpload(t, plane, "", "later.txt", len(content), false)
	if status != http.StatusCreated {
		t.Fatalf("open the upload = %d %v, want 201", status, opened)
	}
	id, _ := opened["id"].(string)
	if err := os.WriteFile(filepath.Join(root, "later.txt"), []byte("co-writer"), 0o644); err != nil {
		t.Fatalf("write the file that appears mid-transfer: %v", err)
	}

	status, answer := transferCall(t, plane, http.MethodPut, transferURL(id)+"/content", content)
	if status != http.StatusConflict {
		t.Fatalf("content for a name that appeared = %d %v, want 409", status, answer)
	}
	if code, _ := refusalCode(answer); code != dataplane.CodeUploadConflict {
		t.Fatalf("code = %q, want %q", code, dataplane.CodeUploadConflict)
	}
	if state := nestedString(answer, "transfer", "state"); state != dataplane.TransferStateConflict {
		t.Fatalf("state = %v, want %q", state, dataplane.TransferStateConflict)
	}
	if got, err := os.ReadFile(filepath.Join(root, "later.txt")); err != nil || string(got) != "co-writer" {
		t.Fatalf("target = %q %v, want the co-writer's content", got, err)
	}
	if staged := stagedFiles(t, root); len(staged) != 0 {
		t.Fatalf("staging area holds %v, want the refused upload cleared", staged)
	}
}

// TestUpload__refusesAStagingAreaItCannotCreate checks the answer a session gets
// when the volume will not hold its staging area (FILE-C-4).
func TestUpload__refusesAStagingAreaItCannotCreate(t *testing.T) {
	plane, root := transferPlane(t)
	if err := os.Chmod(root, 0o555); err != nil {
		t.Fatalf("make the volume read-only: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(root, 0o755) })

	status, answer := openUpload(t, plane, "", "report.txt", 4, false)
	if status != http.StatusInternalServerError {
		t.Fatalf("open on a read-only volume = %d %v, want 500", status, answer)
	}
	if code, _ := refusalCode(answer); code != dataplane.CodeFilesUnreadable {
		t.Fatalf("code = %q, want %q", code, dataplane.CodeFilesUnreadable)
	}
	if message := nestedString(answer, "error", "message"); !strings.Contains(message, "传输暂存区") {
		t.Fatalf("refusal = %q, want it to name the staging area", message)
	}
}

// TestUpload__refusesSessionsItCannotStart checks the requests a transfer open
// refuses before a session exists (FILE-C-4).
func TestUpload__refusesSessionsItCannotStart(t *testing.T) {
	plane, root := transferPlane(t)
	writeTree(t, root, "docs/file.txt", "x")
	if err := os.MkdirAll(filepath.Join(root, "taken"), 0o755); err != nil {
		t.Fatalf("create the taken directory: %v", err)
	}

	testCases := []struct {
		name   string
		body   string
		status int
		code   string
	}{
		{name: "a body that is not a request", body: "not json",
			status: http.StatusBadRequest, code: dataplane.CodeTransferInvalid},
		{name: "a direction this surface does not carry",
			body:   `{"direction":"download","name":"a.txt","size":1}`,
			status: http.StatusBadRequest, code: dataplane.CodeTransferInvalid},
		{name: "a missing size", body: `{"path":"","name":"a.txt"}`,
			status: http.StatusBadRequest, code: dataplane.CodeTransferInvalid},
		{name: "a negative size", body: `{"path":"","name":"a.txt","size":-1}`,
			status: http.StatusBadRequest, code: dataplane.CodeTransferInvalid},
		{name: "a directory that is a file", body: `{"path":"docs/file.txt","name":"a.txt","size":1}`,
			status: http.StatusBadRequest, code: dataplane.CodePathInvalid},
		{name: "a directory that is not there", body: `{"path":"missing","name":"a.txt","size":1}`,
			status: http.StatusNotFound, code: dataplane.CodePathNotFound},
		{name: "a target that is an existing directory", body: `{"path":"","name":"taken","size":1}`,
			status: http.StatusBadRequest, code: dataplane.CodePathInvalid},
		{name: "a path that steps out", body: `{"path":"../escape","name":"a.txt","size":1}`,
			status: http.StatusBadRequest, code: dataplane.CodePathInvalid},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			status, answer := transferCall(t, plane, http.MethodPost,
				"/files/volumes/team/bound/transfers", testCase.body)
			if status != testCase.status {
				t.Fatalf("%s = %d %v, want %d", testCase.name, status, answer, testCase.status)
			}
			if code, _ := refusalCode(answer); code != testCase.code {
				t.Fatalf("%s code = %q, want %q", testCase.name, code, testCase.code)
			}
		})
	}
}

// TestUpload__failsASessionWhoseStagedBytesTheHostWillNotWrite checks the two
// failures inside a running session: the staged file cannot be opened, and the
// finished bytes cannot take the target name. Both leave nothing behind at the
// target (FILE-C-4).
func TestUpload__failsASessionWhoseStagedBytesTheHostWillNotWrite(t *testing.T) {
	plane, root := transferPlane(t)
	status, opened := openUpload(t, plane, "", "report.txt", 4, false)
	if status != http.StatusCreated {
		t.Fatalf("open the upload = %d %v, want 201", status, opened)
	}
	id, _ := opened["id"].(string)
	// The staging area disappears between the session opening and its content.
	if err := os.RemoveAll(filepath.Join(root, dataplane.StagingDir)); err != nil {
		t.Fatalf("remove the staging area: %v", err)
	}
	status, answer := transferCall(t, plane, http.MethodPut, transferURL(id)+"/content", "abcd")
	if status != http.StatusInternalServerError {
		t.Fatalf("content without a staging area = %d %v, want 500", status, answer)
	}
	if state := nestedString(answer, "transfer", "state"); state != dataplane.TransferStateFailed {
		t.Fatalf("state = %v, want %q", state, dataplane.TransferStateFailed)
	}
	if _, err := os.Stat(filepath.Join(root, "report.txt")); !os.IsNotExist(err) {
		t.Fatalf("the failed session left the target name behind: %v", err)
	}

	// The target's directory disappears between the session opening and the last
	// chunk, so the finished bytes cannot be renamed into place.
	if err := os.MkdirAll(filepath.Join(root, "later"), 0o755); err != nil {
		t.Fatalf("create the target directory: %v", err)
	}
	status, opened = openUpload(t, plane, "later", "report.txt", 4, false)
	if status != http.StatusCreated {
		t.Fatalf("open the second upload = %d %v, want 201", status, opened)
	}
	id, _ = opened["id"].(string)
	if err := os.RemoveAll(filepath.Join(root, "later")); err != nil {
		t.Fatalf("remove the target directory: %v", err)
	}
	status, answer = transferCall(t, plane, http.MethodPut, transferURL(id)+"/content", "abcd")
	if status != http.StatusInternalServerError {
		t.Fatalf("content into a disappeared target = %d %v, want 500", status, answer)
	}
	if state := nestedString(answer, "transfer", "state"); state != dataplane.TransferStateFailed {
		t.Fatalf("state = %v, want %q", state, dataplane.TransferStateFailed)
	}
	if staged := stagedFiles(t, root); len(staged) != 0 {
		t.Fatalf("staging area holds %v after the failure, want nothing", staged)
	}
}

// TestTransfers__answerSessionsThatHaveSettledOrBelongElsewhere checks the
// session lookups: an identity this service does not hold, one of another
// volume, and one that can no longer be cancelled or receive content (FILE-C-4).
func TestTransfers__answerSessionsThatHaveSettledOrBelongElsewhere(t *testing.T) {
	plane, root := transferPlane(t)
	writeTree(t, root, "seed.txt", "seed")
	if err := os.MkdirAll(filepath.Join(root, "docs"), 0o755); err != nil {
		t.Fatalf("create docs: %v", err)
	}

	if status, answer := transferCall(t, plane, http.MethodGet,
		"/files/volumes/team/bound/transfers/unknown", ""); status != http.StatusNotFound {
		t.Fatalf("progress of an unknown session = %d %v, want 404", status, answer)
	} else if code, _ := refusalCode(answer); code != dataplane.CodeTransferNotFound {
		t.Fatalf("code = %q, want %q", code, dataplane.CodeTransferNotFound)
	}
	if status, answer := transferCall(t, plane, http.MethodPut,
		"/files/volumes/team/bound/transfers/unknown/content", "x"); status != http.StatusNotFound {
		t.Fatalf("content of an unknown session = %d %v, want 404", status, answer)
	}

	status, opened := openUpload(t, plane, "", "settled.txt", 4, false)
	if status != http.StatusCreated {
		t.Fatalf("open the upload = %d %v, want 201", status, opened)
	}
	id, _ := opened["id"].(string)
	// The same identity under another volume is not this volume's session.
	if status, answer := transferCall(t, plane, http.MethodGet,
		"/files/volumes/team/other/transfers/"+id, ""); status != http.StatusNotFound {
		t.Fatalf("progress under another volume = %d %v, want 404", status, answer)
	}
	if status, answer := transferCall(t, plane, http.MethodPut, transferURL(id)+"/content", "abcd"); status != http.StatusOK {
		t.Fatalf("complete the upload = %d %v, want 200", status, answer)
	}
	// A completed session takes neither more content nor a cancellation.
	if status, answer := transferCall(t, plane, http.MethodPut, transferURL(id)+"/content", "abcd"); status != http.StatusConflict {
		t.Fatalf("content for a completed session = %d %v, want 409", status, answer)
	} else if code, _ := refusalCode(answer); code != dataplane.CodeTransferClosed {
		t.Fatalf("code = %q, want %q", code, dataplane.CodeTransferClosed)
	}
	if status, answer := transferCall(t, plane, http.MethodDelete, transferURL(id), ""); status != http.StatusConflict {
		t.Fatalf("cancel of a completed session = %d %v, want 409", status, answer)
	} else if code, _ := refusalCode(answer); code != dataplane.CodeTransferClosed {
		t.Fatalf("code = %q, want %q", code, dataplane.CodeTransferClosed)
	}

	// Cancelling twice is the outcome the window asked for.
	status, opened = openUpload(t, plane, "", "twice.txt", 4, false)
	if status != http.StatusCreated {
		t.Fatalf("open the second upload = %d %v, want 201", status, opened)
	}
	id, _ = opened["id"].(string)
	for round := range 2 {
		status, answer := transferCall(t, plane, http.MethodDelete, transferURL(id), "")
		if status != http.StatusOK {
			t.Fatalf("cancel round %d = %d %v, want 200", round, status, answer)
		}
		if state, _ := answer["state"].(string); state != dataplane.TransferStateCancelled {
			t.Fatalf("cancel round %d state = %v, want %q", round, answer["state"], dataplane.TransferStateCancelled)
		}
	}
	if staged := stagedFiles(t, root); len(staged) != 0 {
		t.Fatalf("staging area holds %v after cancelling, want nothing", staged)
	}
}

// TestTransferProgress__refusesAVolumeTheAccountNoLongerOwns checks that a
// progress read answers the volume's own refusal: the session outlives the
// authorization only until the next request (FILE-C-1, FILE-C-4).
func TestTransferProgress__refusesAVolumeTheAccountNoLongerOwns(t *testing.T) {
	source := &volumes{observed: []dataplane.ObservedVolume{
		volume("bound", account, volumeapi.PhaseBound, "node-a", clock),
	}}
	base := t.TempDir()
	if err := os.MkdirAll(filepath.Join(base, "team", "bound"), 0o755); err != nil {
		t.Fatalf("create the volume directory: %v", err)
	}
	plane := startConfigured(t, dataplane.Config{Volumes: source,
		Roots: dataplane.DirectoryRoots{Base: base}})
	status, opened := openUpload(t, plane, "", "report.txt", 4, false)
	if status != http.StatusCreated {
		t.Fatalf("open the upload = %d %v, want 201", status, opened)
	}
	id, _ := opened["id"].(string)

	// The volume's owner changes while the session is open: the session is not
	// carried into the new owner's scope.
	source.observed[0].Volume.Spec.Owner = foreign
	status, answer := transferCall(t, plane, http.MethodGet, transferURL(id), "")
	if status != http.StatusForbidden {
		t.Fatalf("progress after the volume moved = %d %v, want 403", status, answer)
	}
	if code, _ := refusalCode(answer); code != dataplane.CodeVolumeUnauthorized {
		t.Fatalf("code = %q, want %q", code, dataplane.CodeVolumeUnauthorized)
	}
}

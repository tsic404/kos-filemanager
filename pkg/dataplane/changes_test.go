package dataplane_test

// The cases below drive FILE-C-5 through the data plane's own surface: rename,
// copy, move and delete over a directory this host serves, with no cluster and
// no control plane. They assert what the volume holds afterwards, so a change
// that answers success while leaving a half result is still caught.

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"golang.org/x/sys/unix"

	volumeapi "github.com/tsic404/kosd/pkg/volume"

	"github.com/tsic404/kos-filemanager/pkg/dataplane"
)

// changesPlane builds one service over the volumes it needs: two the account
// owns and one another account owns, plus the base directory they are mounted
// under.
func changesPlane(t *testing.T) (*dataPlane, string) {
	t.Helper()
	base := t.TempDir()
	source := &volumes{observed: []dataplane.ObservedVolume{
		volume("docs", account, volumeapi.PhaseBound, "node-a", clock),
		volume("spare", account, volumeapi.PhaseBound, "node-a", clock),
		volume("bob-data", foreign, volumeapi.PhaseBound, "node-a", clock),
	}}
	plane := startConfigured(t, dataplane.Config{Volumes: source,
		Roots: dataplane.DirectoryRoots{Base: base}})
	for _, name := range []string{"docs", "spare", "bob-data"} {
		if err := os.MkdirAll(filepath.Join(base, "team", name), 0o755); err != nil {
			t.Fatalf("create the %s volume directory: %v", name, err)
		}
	}
	return plane, base
}

// writeTree writes one file below a directory, creating the parents it needs.
func writeTree(t *testing.T, directory, relative, content string) string {
	t.Helper()
	path := filepath.Join(directory, filepath.FromSlash(relative))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("create the directory of %s: %v", relative, err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", relative, err)
	}
	return path
}

// postChange sends one change request and decodes its answer.
func postChange(t *testing.T, plane *dataPlane, operation, body string) (int, map[string]any) {
	t.Helper()
	return transferCall(t, plane, http.MethodPost,
		"/files/volumes/team/docs/"+operation, body)
}

// changeRequest encodes one change request body.
func changeRequest(t *testing.T, body map[string]any) string {
	t.Helper()
	encoded, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("encode the change request: %v", err)
	}
	return string(encoded)
}

// holdsFile reports whether one path exists and reads back the expected content.
func holdsFile(t *testing.T, path, content string) bool {
	t.Helper()
	read, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	return string(read) == content
}

// absent reports whether one path no longer exists.
func absent(t *testing.T, path string) bool {
	t.Helper()
	_, err := os.Lstat(path)
	return os.IsNotExist(err)
}

// TestRename__movesTheEntryWithinItsDirectory checks the ordinary rename
// (FILE-C-5): the answer names both paths and the volume holds only the new one.
func TestRename__movesTheEntryWithinItsDirectory(t *testing.T) {
	plane, base := changesPlane(t)
	root := filepath.Join(base, "team", "docs")
	writeTree(t, root, "notes.txt", "draft")

	status, answer := postChange(t, plane, "rename",
		changeRequest(t, map[string]any{"path": "notes.txt", "name": "final.txt"}))
	if status != http.StatusOK {
		t.Fatalf("rename = %d %v, want 200", status, answer)
	}
	if operation, _ := answer["operation"].(string); operation != "rename" {
		t.Fatalf("rename operation = %v, want rename", answer["operation"])
	}
	if target, _ := answer["targetPath"].(string); target != "final.txt" {
		t.Fatalf("rename targetPath = %v, want final.txt", answer["targetPath"])
	}
	if target, _ := answer["targetVolume"].(string); target != "team/docs" {
		t.Fatalf("rename targetVolume = %v, want team/docs", answer["targetVolume"])
	}
	if !holdsFile(t, filepath.Join(root, "final.txt"), "draft") {
		t.Fatalf("the renamed entry does not hold the source content")
	}
	if !absent(t, filepath.Join(root, "notes.txt")) {
		t.Fatalf("the source name stayed after the rename")
	}

	// A nested entry keeps its directory.
	writeTree(t, root, "docs/inner.txt", "nested")
	if status, answer := postChange(t, plane, "rename",
		changeRequest(t, map[string]any{"path": "docs/inner.txt", "name": "outer.txt"})); status != http.StatusOK {
		t.Fatalf("nested rename = %d %v, want 200", status, answer)
	}
	if !holdsFile(t, filepath.Join(root, "docs", "outer.txt"), "nested") {
		t.Fatalf("the nested rename did not land in its own directory")
	}
}

// TestRename__refusesATakenNameWithoutTouchingEitherEntry checks the conflict
// rule: the target is never replaced (FILE-C-5).
func TestRename__refusesATakenNameWithoutTouchingEitherEntry(t *testing.T) {
	plane, base := changesPlane(t)
	root := filepath.Join(base, "team", "docs")
	writeTree(t, root, "notes.txt", "source")
	writeTree(t, root, "keep.txt", "target")

	status, answer := postChange(t, plane, "rename",
		changeRequest(t, map[string]any{"path": "notes.txt", "name": "keep.txt"}))
	if status != http.StatusConflict {
		t.Fatalf("rename onto a taken name = %d %v, want 409", status, answer)
	}
	if code, _ := refusalCode(answer); code != dataplane.CodeTargetExists {
		t.Fatalf("refusal code = %q, want %q", code, dataplane.CodeTargetExists)
	}
	if message := nestedString(answer, "error", "message"); !strings.Contains(message, "team/docs:keep.txt") {
		t.Fatalf("refusal = %q, want it to name the taken target", message)
	}
	if !holdsFile(t, filepath.Join(root, "notes.txt"), "source") {
		t.Fatalf("the refused rename touched the source")
	}
	if !holdsFile(t, filepath.Join(root, "keep.txt"), "target") {
		t.Fatalf("the refused rename replaced the target")
	}
}

// TestRename__refusesTheVolumeRootAnInvalidNameAndAMissingEntry checks the three
// request shapes a rename refuses before it writes anything.
func TestRename__refusesTheVolumeRootAnInvalidNameAndAMissingEntry(t *testing.T) {
	plane, base := changesPlane(t)
	writeTree(t, filepath.Join(base, "team", "docs"), "notes.txt", "source")

	testCases := []struct {
		name   string
		body   map[string]any
		status int
		code   string
	}{
		{name: "the volume root", body: map[string]any{"path": "", "name": "x.txt"},
			status: http.StatusBadRequest, code: dataplane.CodePathInvalid},
		{name: "a name with a separator", body: map[string]any{"path": "notes.txt", "name": "a/b.txt"},
			status: http.StatusBadRequest, code: dataplane.CodePathInvalid},
		{name: "an empty name", body: map[string]any{"path": "notes.txt", "name": ""},
			status: http.StatusBadRequest, code: dataplane.CodePathInvalid},
		{name: "a path that steps out", body: map[string]any{"path": "../escape.txt", "name": "x.txt"},
			status: http.StatusBadRequest, code: dataplane.CodePathInvalid},
		{name: "a missing entry", body: map[string]any{"path": "missing.txt", "name": "x.txt"},
			status: http.StatusNotFound, code: dataplane.CodePathNotFound},
		{name: "a body that is not a request", body: nil,
			status: http.StatusBadRequest, code: dataplane.CodePathInvalid},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			body := "not json"
			if testCase.body != nil {
				body = changeRequest(t, testCase.body)
			}
			status, answer := postChange(t, plane, "rename", body)
			if status != testCase.status {
				t.Fatalf("%s = %d %v, want %d", testCase.name, status, answer, testCase.status)
			}
			if code, _ := refusalCode(answer); code != testCase.code {
				t.Fatalf("%s code = %q, want %q", testCase.name, code, testCase.code)
			}
		})
	}
}

// TestCopy__reproducesAFileADirectoryTreeAndASymbolicLink checks the copy of
// every entry kind the volume can hold (FILE-C-5): content, permissions and the
// link itself, not the path it names.
func TestCopy__reproducesAFileADirectoryTreeAndASymbolicLink(t *testing.T) {
	plane, base := changesPlane(t)
	source := filepath.Join(base, "team", "docs")
	target := filepath.Join(base, "team", "spare")
	writeTree(t, source, "report.txt", "quarterly")
	writeTree(t, source, "tree/nested/deep.txt", "deep")
	writeTree(t, source, "tree/readonly.txt", "ro")
	if err := os.Chmod(filepath.Join(source, "tree"), 0o555); err != nil {
		t.Fatalf("make the source tree read-only: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(filepath.Join(source, "tree"), 0o755) })
	if err := os.Symlink("report.txt", filepath.Join(source, "link.txt")); err != nil {
		t.Fatalf("create the symbolic link: %v", err)
	}

	for _, testCase := range []struct{ path, at, content string }{
		{path: "report.txt", at: "copied.txt", content: "quarterly"},
		{path: "tree", at: "copied-tree", content: "deep"},
	} {
		status, answer := postChange(t, plane, "copy", changeRequest(t, map[string]any{
			"path":   testCase.path,
			"target": map[string]any{"namespace": "team", "name": "spare", "path": testCase.at},
		}))
		if status != http.StatusOK {
			t.Fatalf("copy %s = %d %v, want 200", testCase.path, status, answer)
		}
		if operation, _ := answer["operation"].(string); operation != "copy" {
			t.Fatalf("copy operation = %v, want copy", answer["operation"])
		}
		if volume, _ := answer["targetVolume"].(string); volume != "team/spare" {
			t.Fatalf("copy targetVolume = %v, want team/spare", answer["targetVolume"])
		}
	}
	if !holdsFile(t, filepath.Join(target, "copied.txt"), "quarterly") {
		t.Fatalf("the copied file does not hold the source content")
	}
	if !holdsFile(t, filepath.Join(target, "copied-tree", "nested", "deep.txt"), "deep") {
		t.Fatalf("the copied tree lost its nested content")
	}
	// A copy gives the directory the source's mode once its content is in place.
	info, err := os.Stat(filepath.Join(target, "copied-tree"))
	if err != nil {
		t.Fatalf("stat the copied tree: %v", err)
	}
	if info.Mode().Perm() != 0o555 {
		t.Fatalf("copied tree mode = %v, want the source's 0555", info.Mode().Perm())
	}
	// The copy carries the source's mode, so the directory is restored before
	// the temporary tree is removed.
	t.Cleanup(func() { _ = os.Chmod(filepath.Join(target, "copied-tree"), 0o755) })

	status, answer := postChange(t, plane, "copy", changeRequest(t, map[string]any{
		"path":   "link.txt",
		"target": map[string]any{"name": "spare", "path": "copied-link.txt"},
	}))
	if status != http.StatusOK {
		t.Fatalf("copy the symbolic link = %d %v, want 200", status, answer)
	}
	link, err := os.Readlink(filepath.Join(target, "copied-link.txt"))
	if err != nil {
		t.Fatalf("read the copied link: %v", err)
	}
	if link != "report.txt" {
		t.Fatalf("copied link = %q, want the link itself copied", link)
	}
	if leftovers := partialsIn(t, target); len(leftovers) != 0 {
		t.Fatalf("the destination holds staging entries %v after copying", leftovers)
	}
}

// partialsIn lists the staging entries one directory holds.
func partialsIn(t *testing.T, directory string) []string {
	t.Helper()
	entries, err := os.ReadDir(directory)
	if err != nil {
		t.Fatalf("read %s: %v", directory, err)
	}
	names := make([]string, 0)
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".kos-partial-") {
			names = append(names, entry.Name())
		}
	}
	return names
}

// TestCopy__refusesConflictingAndUnreachableTargets checks the targets a copy
// refuses: a taken name, a directory that is not there, a target inside the
// source, a volume that does not exist, and a volume that exists but belongs to
// another account (FILE-C-5, FILE-C-1).
func TestCopy__refusesConflictingAndUnreachableTargets(t *testing.T) {
	plane, base := changesPlane(t)
	source := filepath.Join(base, "team", "docs")
	writeTree(t, source, "report.txt", "source")
	writeTree(t, source, "keep.txt", "target")
	if err := os.MkdirAll(filepath.Join(source, "tree", "inner"), 0o755); err != nil {
		t.Fatalf("create the source tree: %v", err)
	}

	testCases := []struct {
		name   string
		body   map[string]any
		status int
		code   string
	}{
		{name: "a taken name", body: map[string]any{"path": "report.txt",
			"target": map[string]any{"path": "keep.txt"}}, status: http.StatusConflict, code: dataplane.CodeTargetExists},
		{name: "a target directory that is not there", body: map[string]any{"path": "report.txt",
			"target": map[string]any{"path": "missing/copied.txt"}}, status: http.StatusNotFound, code: dataplane.CodePathNotFound},
		{name: "a target directory that is a file", body: map[string]any{"path": "report.txt",
			"target": map[string]any{"path": "keep.txt/copied.txt"}}, status: http.StatusBadRequest, code: dataplane.CodePathInvalid},
		{name: "a target inside the source", body: map[string]any{"path": "tree",
			"target": map[string]any{"path": "tree/inner/copied"}}, status: http.StatusBadRequest, code: dataplane.CodePathInvalid},
		{name: "the volume root as the target", body: map[string]any{"path": "report.txt",
			"target": map[string]any{"path": ""}}, status: http.StatusBadRequest, code: dataplane.CodePathInvalid},
		{name: "the volume root as the source", body: map[string]any{"path": "",
			"target": map[string]any{"path": "copied.txt"}}, status: http.StatusBadRequest, code: dataplane.CodePathInvalid},
		{name: "a volume that is not there", body: map[string]any{"path": "report.txt",
			"target": map[string]any{"namespace": "team", "name": "missing", "path": "copied.txt"}},
			status: http.StatusNotFound, code: dataplane.CodeVolumeNotFound},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			status, answer := postChange(t, plane, "copy", changeRequest(t, testCase.body))
			if status != testCase.status {
				t.Fatalf("%s = %d %v, want %d", testCase.name, status, answer, testCase.status)
			}
			if code, _ := refusalCode(answer); code != testCase.code {
				t.Fatalf("%s code = %q, want %q", testCase.name, code, testCase.code)
			}
			if leftovers := partialsIn(t, source); len(leftovers) != 0 {
				t.Fatalf("%s left staging entries %v in the source", testCase.name, leftovers)
			}
		})
	}

	// The target volume exists and belongs to the other account: the refusal is
	// the ownership one, not "not found", and neither side changes. A volume
	// lookup that lost its owner check would land the copy here.
	foreignRoot := filepath.Join(base, "team", "bob-data")
	writeTree(t, foreignRoot, "kept.txt", "bob-content")
	status, answer := postChange(t, plane, "copy", changeRequest(t, map[string]any{
		"path":   "report.txt",
		"target": map[string]any{"namespace": "team", "name": "bob-data", "path": "copied.txt"},
	}))
	if status != http.StatusForbidden {
		t.Fatalf("copy into another account's volume = %d %v, want 403", status, answer)
	}
	if code, _ := refusalCode(answer); code != dataplane.CodeVolumeUnauthorized {
		t.Fatalf("code = %q, want %q", code, dataplane.CodeVolumeUnauthorized)
	}
	if !holdsFile(t, filepath.Join(source, "report.txt"), "source") {
		t.Fatalf("the refused copy touched the source")
	}
	if !holdsFile(t, filepath.Join(foreignRoot, "kept.txt"), "bob-content") {
		t.Fatalf("the refused copy touched the target volume's existing entry")
	}
	if !absent(t, filepath.Join(foreignRoot, "copied.txt")) {
		t.Fatalf("the refused copy landed in another account's volume")
	}
	if leftovers := partialsIn(t, foreignRoot); len(leftovers) != 0 {
		t.Fatalf("the refused copy left staging entries %v in the target volume", leftovers)
	}
}

// TestCopy__refusesAnEntryThatIsNotAFileOrDirectory checks the source kinds a
// copy cannot reproduce.
func TestCopy__refusesAnEntryThatIsNotAFileOrDirectory(t *testing.T) {
	plane, base := changesPlane(t)
	source := filepath.Join(base, "team", "docs")
	fifo := filepath.Join(source, "pipe")
	if err := unix.Mkfifo(fifo, 0o644); err != nil {
		t.Fatalf("create the named pipe: %v", err)
	}
	status, answer := postChange(t, plane, "copy", changeRequest(t, map[string]any{
		"path": "pipe", "target": map[string]any{"path": "copied-pipe"},
	}))
	if status != http.StatusBadRequest {
		t.Fatalf("copy a named pipe = %d %v, want 400", status, answer)
	}
	if code, _ := refusalCode(answer); code != dataplane.CodePathInvalid {
		t.Fatalf("code = %q, want %q", code, dataplane.CodePathInvalid)
	}
	if message := nestedString(answer, "error", "message"); !strings.Contains(message, "不是普通文件或目录") {
		t.Fatalf("refusal = %q, want it to name the kind", message)
	}
}

// TestCopy__leavesNoHalfResultInAnUnwritableTarget checks the failure path: a
// target directory the process cannot write answers its reason and the
// destination holds neither the copy nor a staging entry (FILE-C-5).
func TestCopy__leavesNoHalfResultInAnUnwritableTarget(t *testing.T) {
	plane, base := changesPlane(t)
	source := filepath.Join(base, "team", "docs")
	target := filepath.Join(base, "team", "spare")
	writeTree(t, source, "report.txt", "source")
	locked := filepath.Join(target, "locked")
	if err := os.MkdirAll(locked, 0o555); err != nil {
		t.Fatalf("create the read-only target directory: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })

	status, answer := postChange(t, plane, "copy", changeRequest(t, map[string]any{
		"path": "report.txt", "target": map[string]any{"name": "spare", "path": "locked/copied.txt"},
	}))
	if status != http.StatusForbidden {
		t.Fatalf("copy into a read-only directory = %d %v, want 403", status, answer)
	}
	if code, _ := refusalCode(answer); code != dataplane.CodeFilesWriteFailed {
		t.Fatalf("code = %q, want %q", code, dataplane.CodeFilesWriteFailed)
	}
	if leftovers := partialsIn(t, locked); len(leftovers) != 0 {
		t.Fatalf("the target holds staging entries %v after the failure", leftovers)
	}
	if !absent(t, filepath.Join(locked, "copied.txt")) {
		t.Fatalf("the failed copy left the target name behind")
	}
	if !holdsFile(t, filepath.Join(source, "report.txt"), "source") {
		t.Fatalf("the failed copy touched the source")
	}
}

// TestMove__renamesWithinOneVolumeAndCopiesAcrossVolumes checks the two shapes a
// move takes: inside one volume it renames, across volumes the copy lands first
// and the source is emptied (FILE-C-5).
func TestMove__renamesWithinOneVolumeAndCopiesAcrossVolumes(t *testing.T) {
	plane, base := changesPlane(t)
	source := filepath.Join(base, "team", "docs")
	target := filepath.Join(base, "team", "spare")
	writeTree(t, source, "inside.txt", "inside")
	writeTree(t, source, "tree/file.txt", "across")

	status, answer := postChange(t, plane, "move", changeRequest(t, map[string]any{
		"path": "inside.txt", "target": map[string]any{"path": "renamed.txt"},
	}))
	if status != http.StatusOK {
		t.Fatalf("move inside one volume = %d %v, want 200", status, answer)
	}
	if !holdsFile(t, filepath.Join(source, "renamed.txt"), "inside") {
		t.Fatalf("the move inside one volume did not rename the entry")
	}
	if !absent(t, filepath.Join(source, "inside.txt")) {
		t.Fatalf("the move inside one volume kept the source name")
	}

	status, answer = postChange(t, plane, "move", changeRequest(t, map[string]any{
		"path": "tree", "target": map[string]any{"name": "spare", "path": "moved-tree"},
	}))
	if status != http.StatusOK {
		t.Fatalf("move across volumes = %d %v, want 200", status, answer)
	}
	if !holdsFile(t, filepath.Join(target, "moved-tree", "file.txt"), "across") {
		t.Fatalf("the move did not land the copy")
	}
	if !absent(t, filepath.Join(source, "tree")) {
		t.Fatalf("the move did not empty the source")
	}
}

// TestMove__refusesASourceItCouldNotEmptyBeforeTheCopyLands checks the refusal a
// move gives when part of the source cannot be removed: nothing moves (FILE-C-5).
func TestMove__refusesASourceItCouldNotEmptyBeforeTheCopyLands(t *testing.T) {
	plane, base := changesPlane(t)
	source := filepath.Join(base, "team", "docs")
	target := filepath.Join(base, "team", "spare")
	writeTree(t, source, "tree/file.txt", "content")
	locked := filepath.Join(source, "tree", "locked")
	if err := os.Mkdir(locked, 0o555); err != nil {
		t.Fatalf("create the read-only directory: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })

	status, answer := postChange(t, plane, "move", changeRequest(t, map[string]any{
		"path": "tree", "target": map[string]any{"name": "spare", "path": "moved-tree"},
	}))
	if status != http.StatusConflict {
		t.Fatalf("move of a source it could not empty = %d %v, want 409", status, answer)
	}
	if code, _ := refusalCode(answer); code != dataplane.CodePathNotRemovable {
		t.Fatalf("code = %q, want %q", code, dataplane.CodePathNotRemovable)
	}
	if message := nestedString(answer, "error", "message"); !strings.Contains(message, "源与目标都未改动") {
		t.Fatalf("refusal = %q, want it to state that nothing changed", message)
	}
	if !holdsFile(t, filepath.Join(source, "tree", "file.txt"), "content") {
		t.Fatalf("the refused move touched the source")
	}
	if !absent(t, filepath.Join(target, "moved-tree")) {
		t.Fatalf("the refused move landed a copy")
	}
}

// TestDelete__answersWhatItWouldRemoveUntilConfirmed checks the confirmation
// rule (FILE-C-5): an unconfirmed delete removes nothing, names the exact tree
// it would take, and leaves every file readable; the confirmed one removes it.
func TestDelete__answersWhatItWouldRemoveUntilConfirmed(t *testing.T) {
	plane, base := changesPlane(t)
	root := filepath.Join(base, "team", "docs")
	original := map[string]string{
		"tree/a.txt":        "a",
		"tree/b.txt":        "b",
		"tree/nested/c.txt": "c",
	}
	for relative, content := range original {
		writeTree(t, root, relative, content)
	}

	status, answer := postChange(t, plane, "delete", changeRequest(t, map[string]any{"path": "tree"}))
	if status != http.StatusConflict {
		t.Fatalf("unconfirmed delete = %d %v, want 409", status, answer)
	}
	if code, _ := refusalCode(answer); code != dataplane.CodeDeleteUnconfirmed {
		t.Fatalf("code = %q, want %q", code, dataplane.CodeDeleteUnconfirmed)
	}
	confirmation, ok := answer["confirmation"].(map[string]any)
	if !ok {
		t.Fatalf("answer carries no confirmation: %v", answer)
	}
	if count, _ := confirmation["entryCount"].(float64); int(count) != 4 {
		t.Fatalf("entryCount = %v, want the four entries the tree holds", confirmation["entryCount"])
	}
	if count, _ := confirmation["subdirectoryCount"].(float64); int(count) != 1 {
		t.Fatalf("subdirectoryCount = %v, want the one subdirectory", confirmation["subdirectoryCount"])
	}
	// The names are the entries directly inside the directory, in name order.
	if names := stringList(t, confirmation["entries"]); !reflect.DeepEqual(names, []string{"a.txt", "b.txt", "nested"}) {
		t.Fatalf("entries = %v, want the directory's own entries in name order", names)
	}
	if message := nestedString(answer, "error", "message"); !strings.Contains(message, "4 个条目") ||
		!strings.Contains(message, "1 个子目录") {
		t.Fatalf("confirmation message = %q, want the counts", message)
	}
	// Nothing was removed yet: every preset file still reads back unchanged, so
	// a delete that removed part of the tree before the confirmation fails here.
	for relative, content := range original {
		if !holdsFile(t, filepath.Join(root, relative), content) {
			t.Fatalf("the unconfirmed delete removed or changed %s", relative)
		}
	}

	status, answer = postChange(t, plane, "delete", changeRequest(t, map[string]any{"path": "tree", "confirm": true}))
	if status != http.StatusOK {
		t.Fatalf("confirmed delete = %d %v, want 200", status, answer)
	}
	if deleted, _ := answer["deleted"].(bool); !deleted {
		t.Fatalf("confirmed delete answer = %v, want it marked deleted", answer)
	}
	if !absent(t, filepath.Join(root, "tree")) {
		t.Fatalf("the confirmed delete left the tree behind")
	}
}

// stringList reads one list of strings from an answer.
func stringList(t *testing.T, raw any) []string {
	t.Helper()
	items, ok := raw.([]any)
	if !ok {
		t.Fatalf("answer field is not a list: %v", raw)
	}
	values := make([]string, 0, len(items))
	for _, item := range items {
		value, _ := item.(string)
		values = append(values, value)
	}
	return values
}

// TestDelete__refusesTheVolumeRootAMissingEntryAndAnUnremovableTree checks the
// three refusals a delete gives before it removes anything (FILE-C-5).
func TestDelete__refusesTheVolumeRootAMissingEntryAndAnUnremovableTree(t *testing.T) {
	plane, base := changesPlane(t)
	root := filepath.Join(base, "team", "docs")
	writeTree(t, root, "tree/file.txt", "content")
	locked := filepath.Join(root, "tree", "locked")
	if err := os.Mkdir(locked, 0o555); err != nil {
		t.Fatalf("create the read-only directory: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })

	if status, answer := postChange(t, plane, "delete",
		changeRequest(t, map[string]any{"path": "", "confirm": true})); status != http.StatusBadRequest {
		t.Fatalf("delete of the volume root = %d %v, want 400", status, answer)
	} else if code, _ := refusalCode(answer); code != dataplane.CodeVolumeRootProtected {
		t.Fatalf("volume root code = %q, want %q", code, dataplane.CodeVolumeRootProtected)
	}
	if status, answer := postChange(t, plane, "delete",
		changeRequest(t, map[string]any{"path": "missing", "confirm": true})); status != http.StatusNotFound {
		t.Fatalf("delete of a missing entry = %d %v, want 404", status, answer)
	}
	status, answer := postChange(t, plane, "delete",
		changeRequest(t, map[string]any{"path": "tree", "confirm": true}))
	if status != http.StatusConflict {
		t.Fatalf("delete of a tree with a read-only directory = %d %v, want 409", status, answer)
	}
	if code, _ := refusalCode(answer); code != dataplane.CodePathNotRemovable {
		t.Fatalf("code = %q, want %q", code, dataplane.CodePathNotRemovable)
	}
	if message := nestedString(answer, "error", "message"); !strings.Contains(message, "未删除任何内容") {
		t.Fatalf("refusal = %q, want it to state that nothing was removed", message)
	}
	if !holdsFile(t, filepath.Join(root, "tree", "file.txt"), "content") {
		t.Fatalf("the refused delete removed part of the tree")
	}
}

// TestDelete__confirmationListsAtMostTheListingBound checks the bound on the
// names one confirmation carries, while its counts cover the whole tree
// (FILE-C-5, FILE-C-3).
func TestDelete__confirmationListsAtMostTheListingBound(t *testing.T) {
	plane, base := changesPlane(t)
	root := filepath.Join(base, "team", "docs")
	directory := filepath.Join(root, "wide")
	if err := os.MkdirAll(directory, 0o755); err != nil {
		t.Fatalf("create the wide directory: %v", err)
	}
	total := dataplane.MaxDirectoryEntries + 1
	for index := range total {
		name := filepath.Join(directory, fmt.Sprintf("entry-%04d", index))
		if err := os.WriteFile(name, []byte("x"), 0o644); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}

	status, answer := postChange(t, plane, "delete", changeRequest(t, map[string]any{"path": "wide"}))
	if status != http.StatusConflict {
		t.Fatalf("unconfirmed delete = %d %v, want 409", status, answer)
	}
	confirmation, _ := answer["confirmation"].(map[string]any)
	if count, _ := confirmation["entryCount"].(float64); int(count) != total {
		t.Fatalf("entryCount = %v, want %d", confirmation["entryCount"], total)
	}
	if truncated, _ := confirmation["truncated"].(bool); !truncated {
		t.Fatalf("confirmation of %d entries is not marked truncated: %v", total, confirmation)
	}
	if names := stringList(t, confirmation["entries"]); len(names) != dataplane.MaxDirectoryEntries {
		t.Fatalf("confirmation lists %d entries, want the bound %d", len(names), dataplane.MaxDirectoryEntries)
	}
}

// TestChanges__refuseAVolumeThatCannotBeBrowsed checks that a change answers the
// volume's own refusal before it touches any file (FILE-C-2).
func TestChanges__refuseAVolumeThatCannotBeBrowsed(t *testing.T) {
	source := &volumes{observed: []dataplane.ObservedVolume{
		volume("docs", account, volumeapi.PhasePending, "", clock),
	}}
	plane := startConfigured(t, dataplane.Config{Volumes: source,
		Roots: dataplane.DirectoryRoots{Base: t.TempDir()}})
	for _, operation := range []string{"rename", "copy", "move", "delete"} {
		status, answer := postChange(t, plane, operation,
			changeRequest(t, map[string]any{"path": "notes.txt", "name": "x.txt",
				"target": map[string]any{"path": "y.txt"}, "confirm": true}))
		if status != http.StatusConflict {
			t.Fatalf("%s on a pending volume = %d %v, want 409", operation, status, answer)
		}
		if code, _ := refusalCode(answer); code != dataplane.CodeVolumeUnavailable {
			t.Fatalf("%s code = %q, want %q", operation, code, dataplane.CodeVolumeUnavailable)
		}
	}
}

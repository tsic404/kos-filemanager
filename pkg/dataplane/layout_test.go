package dataplane

// The cases below cover the rules a request handler only reaches in passing:
// path hygiene, entry naming, the type tables and the answers a failed removal
// states. They call the rule directly, so a boundary the HTTP surface cannot
// drive — a permission bit, a name the filesystem reports as neither file nor
// directory — still has an assertion of its own.

import (
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsic404/kosd/api/v1beta1"
	volumeapi "github.com/tsic404/kosd/pkg/volume"
)

// fakeInfo is one filesystem report the tests can state directly, so an entry
// kind the host cannot produce on demand (a device, a socket) still has a case.
type fakeInfo struct {
	name    string
	size    int64
	mode    fs.FileMode
	modTime time.Time
}

func (f fakeInfo) Name() string       { return f.name }
func (f fakeInfo) Size() int64        { return f.size }
func (f fakeInfo) Mode() fs.FileMode  { return f.mode }
func (f fakeInfo) ModTime() time.Time { return f.modTime }
func (f fakeInfo) IsDir() bool        { return f.mode.IsDir() }
func (f fakeInfo) Sys() any           { return nil }

// openRoot opens one directory as the volume root the rules address.
func openRoot(t *testing.T, directory string) *os.Root {
	t.Helper()
	root, err := os.OpenRoot(directory)
	if err != nil {
		t.Fatalf("open %s as a volume root: %v", directory, err)
	}
	t.Cleanup(func() { _ = root.Close() })
	return root
}

// TestCleanPath__refusesAbsoluteParentAndNulPaths checks the paths a request may
// address: the name stays relative and never carries a step upwards, while
// redundant separators are normalised rather than refused.
func TestCleanPath__refusesAbsoluteParentAndNulPaths(t *testing.T) {
	testCases := []struct {
		name   string
		raw    string
		want   string
		accept bool
	}{
		{name: "empty addresses the volume root", raw: "", want: "", accept: true},
		{name: "plain name", raw: "notes.txt", want: "notes.txt", accept: true},
		{name: "nested path", raw: "docs/reports/q1.txt", want: "docs/reports/q1.txt", accept: true},
		{name: "redundant separators and dot steps", raw: "docs//./reports/./", want: "docs/reports", accept: true},
		{name: "absolute path", raw: "/etc/passwd", accept: false},
		{name: "parent step", raw: "docs/../secret.txt", accept: false},
		{name: "leading parent step", raw: "../outside", accept: false},
		{name: "nul byte", raw: "docs/\x00.txt", accept: false},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			got, accept := cleanPath(testCase.raw)
			if accept != testCase.accept {
				t.Fatalf("cleanPath(%q) accepted = %v, want %v", testCase.raw, accept, testCase.accept)
			}
			if got != testCase.want {
				t.Fatalf("cleanPath(%q) = %q, want %q", testCase.raw, got, testCase.want)
			}
		})
	}
}

// TestCleanName__refusesNamesThatAddressAnotherDirectory checks the one new
// base name a rename may take.
func TestCleanName__refusesNamesThatAddressAnotherDirectory(t *testing.T) {
	for _, refused := range []string{"", ".", "..", "docs/x.txt", `docs\x.txt`, "x\x00.txt"} {
		if name, ok := cleanName(refused); ok {
			t.Fatalf("cleanName(%q) = %q, accepted, want a refusal", refused, name)
		}
	}
	for _, accepted := range []string{"notes.txt", "报告 2026.md", ".hidden"} {
		name, ok := cleanName(accepted)
		if !ok || name != accepted {
			t.Fatalf("cleanName(%q) = %q %v, want the name kept", accepted, name, ok)
		}
	}
}

// TestRelativePaths__addressTheRootAsTheEmptyPath checks the two spellings the
// rules use for "the volume root" and for one entry below a directory.
func TestRelativePaths__addressTheRootAsTheEmptyPath(t *testing.T) {
	if got := insidePath(""); got != "." {
		t.Fatalf("insidePath(\"\") = %q, want .", got)
	}
	if got := insidePath("docs/a.txt"); got != "docs/a.txt" {
		t.Fatalf("insidePath(docs/a.txt) = %q, want the path unchanged", got)
	}
	if got := directoryOf("docs/a.txt"); got != "docs" {
		t.Fatalf("directoryOf(docs/a.txt) = %q, want docs", got)
	}
	if got := directoryOf("a.txt"); got != "" {
		t.Fatalf("directoryOf(a.txt) = %q, want the root", got)
	}
	if got := joinRelative("", "a.txt"); got != "a.txt" {
		t.Fatalf("joinRelative(root, a.txt) = %q, want a.txt", got)
	}
	if got := joinRelative("docs", "a.txt"); got != "docs/a.txt" {
		t.Fatalf("joinRelative(docs, a.txt) = %q, want docs/a.txt", got)
	}
}

// TestWithinRoot__acceptsTheRootAndItsDescendantsOnly checks the containment
// test a resolved path has to pass before its content is read.
func TestWithinRoot__acceptsTheRootAndItsDescendantsOnly(t *testing.T) {
	root := string(os.PathSeparator) + filepath.Join("srv", "volumes")
	if !withinRoot(root, root) {
		t.Fatalf("withinRoot(%q, %q) = false, want the root itself accepted", root, root)
	}
	if !withinRoot(root, filepath.Join(root, "docs", "a.txt")) {
		t.Fatalf("a descendant path was refused")
	}
	if withinRoot(root, root+"-other/a.txt") {
		t.Fatalf("a sibling whose name starts with the root was accepted")
	}
	if withinRoot(root, filepath.Join(string(os.PathSeparator), "etc", "passwd")) {
		t.Fatalf("a path outside the root was accepted")
	}
}

// TestEntryKind__namesEveryKindADirectoryCanHold checks the four kinds a listing
// reports, including the ones this host cannot create on demand.
func TestEntryKind__namesEveryKindADirectoryCanHold(t *testing.T) {
	testCases := []struct {
		name string
		info fs.FileInfo
		want string
	}{
		{name: "regular file", info: fakeInfo{mode: 0o644}, want: KindFile},
		{name: "directory", info: fakeInfo{mode: fs.ModeDir | 0o755}, want: KindDirectory},
		{name: "symbolic link", info: fakeInfo{mode: fs.ModeSymlink | 0o777}, want: KindSymlink},
		{name: "device", info: fakeInfo{mode: fs.ModeDevice | 0o600}, want: KindOther},
		{name: "socket", info: fakeInfo{mode: fs.ModeSocket | 0o600}, want: KindOther},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			if got := entryKind(testCase.info); got != testCase.want {
				t.Fatalf("entryKind(%s) = %q, want %q", testCase.name, got, testCase.want)
			}
		})
	}
}

// TestEntrySize__reportsNoBytesForADirectory checks the size a window shows.
func TestEntrySize__reportsNoBytesForADirectory(t *testing.T) {
	if got := entrySize(fakeInfo{mode: fs.ModeDir | 0o755, size: 4096}); got != 0 {
		t.Fatalf("entrySize(directory) = %d, want 0", got)
	}
	if got := entrySize(fakeInfo{mode: 0o644, size: 11}); got != 11 {
		t.Fatalf("entrySize(file) = %d, want 11", got)
	}
}

// writeTempFile writes one file below a fresh directory and returns its path.
func writeTempFile(t *testing.T, name, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}
	return path
}

// TestPreviewType__decidesByExtensionThenByContent checks the type decision: a
// known extension wins, an unknown one is sniffed from the first bytes, and a
// type this service does not render is reported as unsupported.
func TestPreviewType__decidesByExtensionThenByContent(t *testing.T) {
	png := "\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR"
	testCases := []struct {
		name        string
		file        string
		content     string
		kind        string
		contentType string
		accept      bool
	}{
		{name: "text extension", file: "notes.txt", content: "plain", kind: PreviewText,
			contentType: "text/plain; charset=utf-8", accept: true},
		{name: "markdown extension", file: "notes.MD", content: "plain", kind: PreviewText,
			contentType: "text/markdown; charset=utf-8", accept: true},
		{name: "image extension", file: "photo.png", content: "not really a png", kind: PreviewImage,
			contentType: "image/png", accept: true},
		{name: "unknown extension sniffed as text", file: "notes.note", content: "hello there\n",
			kind: PreviewText, contentType: "text/plain; charset=utf-8", accept: true},
		{name: "unknown extension sniffed as an image", file: "photo.bin", content: png,
			kind: PreviewImage, contentType: "image/png", accept: true},
		{name: "no extension at all", file: "README", content: "# title\n", kind: PreviewText,
			contentType: "text/plain; charset=utf-8", accept: true},
		{name: "binary content", file: "blob.dat", content: "\x00\x01\x02\x03binary", accept: false},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			file, err := os.Open(writeTempFile(t, testCase.file, testCase.content))
			if err != nil {
				t.Fatalf("open the file: %v", err)
			}
			defer file.Close()
			kind, contentType, accept := previewType(testCase.file, file)
			if accept != testCase.accept {
				t.Fatalf("previewType(%s) accepted = %v, want %v", testCase.file, accept, testCase.accept)
			}
			if !accept {
				return
			}
			if kind != testCase.kind {
				t.Fatalf("previewType(%s) kind = %q, want %q", testCase.file, kind, testCase.kind)
			}
			if contentType != testCase.contentType {
				t.Fatalf("previewType(%s) contentType = %q, want %q", testCase.file, contentType, testCase.contentType)
			}
			// The sniffing read leaves the file at its beginning, so the preview
			// that follows reads the whole content.
			head := make([]byte, 4)
			read, err := file.Read(head)
			if err != nil && read == 0 {
				t.Fatalf("the file was left at its end: %v", err)
			}
			if string(head[:read]) != testCase.content[:read] {
				t.Fatalf("the file was not rewound: read %q, want %q", head[:read], testCase.content[:read])
			}
		})
	}
}

// TestDescribeType__namesTheExtensionOrTheSniffedContent checks the type a
// refusal shows, including the reason given when the host will not read it.
func TestDescribeType__namesTheExtensionOrTheSniffedContent(t *testing.T) {
	named, err := os.Open(writeTempFile(t, "archive.tar.Z", "x"))
	if err != nil {
		t.Fatalf("open the file: %v", err)
	}
	defer named.Close()
	if got := describeType("archive.tar.Z", named); got != ".z" {
		t.Fatalf("describeType(archive.tar.Z) = %q, want the lower-case extension", got)
	}

	unnamed, err := os.Open(writeTempFile(t, "blob", "\x00\x01\x02binary"))
	if err != nil {
		t.Fatalf("open the file: %v", err)
	}
	defer unnamed.Close()
	if got := describeType("blob", unnamed); got != "application/octet-stream" {
		t.Fatalf("describeType(blob) = %q, want the sniffed type", got)
	}

	closed, err := os.Open(writeTempFile(t, "closed", "x"))
	if err != nil {
		t.Fatalf("open the file: %v", err)
	}
	if err := closed.Close(); err != nil {
		t.Fatalf("close the file: %v", err)
	}
	if got := describeType("closed", closed); got != "未知类型" {
		t.Fatalf("describeType(closed file) = %q, want 未知类型", got)
	}
}

// TestNameAndBoundRules__refuseUnsafeNamesAndTheStagingArea checks the names a
// transfer may write and the paths a browse may not address.
func TestNameAndBoundRules__refuseUnsafeNamesAndTheStagingArea(t *testing.T) {
	for _, refused := range []string{"", ".", "..", "docs/a.txt", `docs\a.txt`, "x\x00.txt", strings.Repeat("a", MaxNameLength+1)} {
		if validUploadName(refused) {
			t.Fatalf("validUploadName(%q) = true, want a refusal", refused)
		}
	}
	if !validUploadName("report.txt") {
		t.Fatalf("validUploadName(report.txt) = false, want it accepted")
	}
	for _, reserved := range []string{StagingDir, StagingDir + "/abc.part"} {
		if !reservedPath(reserved) {
			t.Fatalf("reservedPath(%q) = false, want it reserved", reserved)
		}
	}
	for _, served := range []string{"", "docs", ".kos-transfer", ".kos-transfers-2026"} {
		if reservedPath(served) {
			t.Fatalf("reservedPath(%q) = true, want it servable", served)
		}
	}
	if got := describeBytes(MaxPreviewImageBytes); got != "8388608 字节" {
		t.Fatalf("describeBytes(8MiB) = %q, want the byte count", got)
	}
	if got := downloadType("report.csv"); !strings.HasPrefix(got, "text/csv") {
		t.Fatalf("downloadType(report.csv) = %q, want a known media type", got)
	}
	if got := downloadType("blob.kos-unknown"); got != "application/octet-stream" {
		t.Fatalf("downloadType(blob.kos-unknown) = %q, want application/octet-stream", got)
	}
}

// TestStagingEntry__carriesABoundedBaseNameAndANonce checks the temporary name a
// copy is built at: it stays inside the target directory and names the entry it
// stands for.
func TestStagingEntry__carriesABoundedBaseNameAndANonce(t *testing.T) {
	first := stagingEntry("docs/report.txt")
	if !strings.HasPrefix(first, ".kos-partial-report.txt-") {
		t.Fatalf("stagingEntry = %q, want it to name the entry", first)
	}
	if strings.Contains(strings.TrimPrefix(first, ".kos-partial-report.txt-"), "/") {
		t.Fatalf("stagingEntry = %q, want a single name", first)
	}
	if second := stagingEntry("docs/report.txt"); first == second {
		t.Fatalf("two staging entries share the name %q", first)
	}
	long := stagingEntry(strings.Repeat("n", 40))
	if base := strings.TrimPrefix(long, ".kos-partial-"); len(base) != 24+1+16 {
		t.Fatalf("stagingEntry of a long name = %q, want the base cut to 24 bytes", long)
	}
}

// TestTargetFreeAndTargetParent__refuseATakenNameAndAMissingDirectory checks the
// two checks a change runs before it writes anything.
func TestTargetFreeAndTargetParent__refuseATakenNameAndAMissingDirectory(t *testing.T) {
	directory := t.TempDir()
	root := openRoot(t, directory)
	if err := os.Mkdir(filepath.Join(directory, "docs"), 0o755); err != nil {
		t.Fatalf("create docs: %v", err)
	}
	if err := os.WriteFile(filepath.Join(directory, "docs", "taken.txt"), []byte("x"), 0o644); err != nil {
		t.Fatalf("write the taken name: %v", err)
	}
	if err := os.WriteFile(filepath.Join(directory, "plain.txt"), []byte("x"), 0o644); err != nil {
		t.Fatalf("write plain.txt: %v", err)
	}

	if rejected := targetFree(root, "docs/free.txt", "team/vol:docs/free.txt"); rejected != nil {
		t.Fatalf("a free target was refused: %+v", rejected)
	}
	taken := targetFree(root, "docs/taken.txt", "team/vol:docs/taken.txt")
	if taken == nil || taken.status != http.StatusConflict || taken.code != CodeTargetExists {
		t.Fatalf("a taken target = %+v, want 409 %s", taken, CodeTargetExists)
	}
	if !strings.Contains(taken.message, "team/vol:docs/taken.txt") {
		t.Fatalf("taken target message = %q, want it to name the target", taken.message)
	}

	if rejected := targetParent(root, "docs/new.txt", "label"); rejected != nil {
		t.Fatalf("an existing target directory was refused: %+v", rejected)
	}
	if rejected := targetParent(root, "new.txt", "label"); rejected != nil {
		t.Fatalf("the volume root was refused as a target directory: %+v", rejected)
	}
	missing := targetParent(root, "missing/new.txt", "label")
	if missing == nil || missing.status != http.StatusNotFound || missing.code != CodePathNotFound {
		t.Fatalf("a missing target directory = %+v, want 404 %s", missing, CodePathNotFound)
	}
	notDirectory := targetParent(root, "plain.txt/new.txt", "label")
	if notDirectory == nil || notDirectory.status != http.StatusBadRequest || notDirectory.code != CodePathInvalid {
		t.Fatalf("a target directory that is a file = %+v, want 400 %s", notDirectory, CodePathInvalid)
	}
}

// TestReadFailure__distinguishesMissingFromUnreadable checks the two answers a
// failed read gives.
func TestReadFailure__distinguishesMissingFromUnreadable(t *testing.T) {
	missing := readFailure("docs/a.txt", fs.ErrNotExist)
	if missing.status != http.StatusNotFound || missing.code != CodePathNotFound {
		t.Fatalf("missing read = %+v, want 404 %s", missing, CodePathNotFound)
	}
	if !strings.Contains(missing.message, "docs/a.txt") {
		t.Fatalf("missing read message = %q, want it to name the path", missing.message)
	}
	unreadable := readFailure("docs/b.txt", errors.New("input/output error"))
	if unreadable.status != http.StatusInternalServerError || unreadable.code != CodeFilesUnreadable {
		t.Fatalf("unreadable read = %+v, want 500 %s", unreadable, CodeFilesUnreadable)
	}
}

// TestDeletionMessage__namesTheKindAndWhatItRemoves checks the wording of the
// confirmation a delete answers with.
func TestDeletionMessage__namesTheKindAndWhatItRemoves(t *testing.T) {
	file := deletionMessage("docs/a.txt", DeletionPreview{EntryCount: 1}, false)
	if !strings.Contains(file, "删除文件 docs/a.txt") || !strings.Contains(file, "1 个条目") {
		t.Fatalf("file confirmation = %q, want the kind and the entry count", file)
	}
	if strings.Contains(file, "子目录") {
		t.Fatalf("file confirmation = %q, want no subdirectory count", file)
	}
	directory := deletionMessage("docs", DeletionPreview{EntryCount: 4, SubdirectoryCount: 2}, true)
	if !strings.Contains(directory, "删除目录 docs") {
		t.Fatalf("directory confirmation = %q, want the kind", directory)
	}
	if !strings.Contains(directory, "4 个条目") || !strings.Contains(directory, "2 个子目录") {
		t.Fatalf("directory confirmation = %q, want the entries and subdirectories", directory)
	}
}

// TestIncompleteMessages__stateWhatStayedBehind checks the two answers that
// report a partial result instead of claiming a state the volume is not in.
func TestIncompleteMessages__stateWhatStayedBehind(t *testing.T) {
	counted := deleteIncompleteMessage("docs", 3, true)
	if !strings.Contains(counted, "docs") || !strings.Contains(counted, "3 个条目") {
		t.Fatalf("counted delete answer = %q, want the remaining count", counted)
	}
	uncounted := deleteIncompleteMessage("docs", 0, false)
	if !strings.Contains(uncounted, "无法统计") {
		t.Fatalf("uncounted delete answer = %q, want it to say the leftover is uncounted", uncounted)
	}
	movedCounted := moveIncompleteMessage("docs/a.txt", "team/target", "docs/a.txt", 2, true)
	if !strings.Contains(movedCounted, "team/target:docs/a.txt") || !strings.Contains(movedCounted, "2 个条目") {
		t.Fatalf("counted move answer = %q, want the landed copy and the leftover", movedCounted)
	}
	movedUncounted := moveIncompleteMessage("docs/a.txt", "team/target", "docs/a.txt", 0, false)
	if !strings.Contains(movedUncounted, "源未能完全删除") {
		t.Fatalf("uncounted move answer = %q, want it to report the source was not emptied", movedUncounted)
	}
}

// TestOperationLabels__nameTheOperationAndTheVolume checks the words the answers
// use for an operation and a volume reference.
func TestOperationLabels__nameTheOperationAndTheVolume(t *testing.T) {
	if got := describeOperation("copy"); got != "复制" {
		t.Fatalf("describeOperation(copy) = %q, want 复制", got)
	}
	if got := describeOperation("move"); got != "移动" {
		t.Fatalf("describeOperation(move) = %q, want 移动", got)
	}
	if got := volumeLabel("team", "docs"); got != "team/docs" {
		t.Fatalf("volumeLabel = %q, want team/docs", got)
	}
	if !sameVolume("team", "docs", "team", "docs") {
		t.Fatalf("sameVolume of one volume = false")
	}
	if sameVolume("team", "docs", "team", "other") || sameVolume("team", "docs", "other", "docs") {
		t.Fatalf("sameVolume reports two volumes as one")
	}
}

// TestDecodeChange__refusesABodyItCannotRead checks that a change request is
// decoded rather than treated as an empty request.
func TestDecodeChange__refusesABodyItCannotRead(t *testing.T) {
	valid := httptest.NewRequest(http.MethodPost, "/files/volumes/team/docs/rename",
		strings.NewReader(`{"path":"docs/a.txt","name":"b.txt"}`))
	var request renameRequest
	if !decodeChange(httptest.NewRecorder(), valid, &request) {
		t.Fatalf("a valid request was refused")
	}
	if request.Path != "docs/a.txt" || request.Name != "b.txt" {
		t.Fatalf("decoded request = %+v, want the named entry", request)
	}

	refused := httptest.NewRecorder()
	broken := httptest.NewRequest(http.MethodPost, "/files/volumes/team/docs/rename",
		strings.NewReader(`not json`))
	if decodeChange(refused, broken, &request) {
		t.Fatalf("a body that is not JSON was accepted")
	}
	if refused.Code != http.StatusBadRequest {
		t.Fatalf("refusal status = %d, want 400", refused.Code)
	}

	invalid := httptest.NewRecorder()
	invalidPath(invalid)
	if invalid.Code != http.StatusBadRequest || !strings.Contains(invalid.Body.String(), CodePathInvalid) {
		t.Fatalf("invalidPath answer = %d %q, want 400 %s", invalid.Code, invalid.Body.String(), CodePathInvalid)
	}
}

// TestResidualEntries__countsWhatAFailedRemovalLeft checks the count one
// incomplete answer states.
func TestResidualEntries__countsWhatAFailedRemovalLeft(t *testing.T) {
	directory := t.TempDir()
	root := openRoot(t, directory)
	if count, counted := residualEntries(root, "missing"); count != 0 || !counted {
		t.Fatalf("residualEntries(missing) = %d %v, want 0 counted", count, counted)
	}
	if err := os.WriteFile(filepath.Join(directory, "a.txt"), []byte("x"), 0o644); err != nil {
		t.Fatalf("write a.txt: %v", err)
	}
	if count, counted := residualEntries(root, "a.txt"); count != 1 || !counted {
		t.Fatalf("residualEntries(file) = %d %v, want 1 counted", count, counted)
	}
	if err := os.MkdirAll(filepath.Join(directory, "docs", "inner"), 0o755); err != nil {
		t.Fatalf("create docs/inner: %v", err)
	}
	for _, name := range []string{"b.txt", "c.txt"} {
		if err := os.WriteFile(filepath.Join(directory, "docs", name), []byte("x"), 0o644); err != nil {
			t.Fatalf("write docs/%s: %v", name, err)
		}
	}
	// docs holds three entries: b.txt, c.txt and inner.
	if count, counted := residualEntries(root, "docs"); count != 3 || !counted {
		t.Fatalf("residualEntries(docs) = %d %v, want the three entries left", count, counted)
	}
}

// TestDirectoryWritable__reportsAnUnwritableDirectoryAndAMissingOne checks the
// read-only probe a removal runs before it touches anything.
func TestDirectoryWritable__reportsAnUnwritableDirectoryAndAMissingOne(t *testing.T) {
	directory := t.TempDir()
	if err := os.Mkdir(filepath.Join(directory, "locked"), 0o555); err != nil {
		t.Fatalf("create the locked directory: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(filepath.Join(directory, "locked"), 0o755) })

	if writable, rejected := directoryWritable(directory, ""); !writable || rejected != nil {
		t.Fatalf("directoryWritable(root) = %v %+v, want the root writable", writable, rejected)
	}
	if writable, rejected := directoryWritable(directory, "missing"); writable || rejected == nil {
		t.Fatalf("directoryWritable(missing) = %v %+v, want a refusal", writable, rejected)
	} else if rejected.status != http.StatusNotFound || rejected.code != CodePathNotFound {
		t.Fatalf("missing directory refusal = %+v, want 404 %s", rejected, CodePathNotFound)
	}
	if writable, rejected := directoryWritable(directory, "locked"); writable || rejected != nil {
		t.Fatalf("directoryWritable(locked) = %v %+v, want it reported not writable", writable, rejected)
	}
}

// TestWritableTree__restoresWritePermissionOnEveryStagedDirectory checks the
// cleanup a failed copy runs before it removes its staging tree.
func TestWritableTree__restoresWritePermissionOnEveryStagedDirectory(t *testing.T) {
	directory := t.TempDir()
	root := openRoot(t, directory)
	staged := filepath.Join(directory, "staged")
	inner := filepath.Join(staged, "inner")
	if err := os.MkdirAll(inner, 0o755); err != nil {
		t.Fatalf("create the staged tree: %v", err)
	}
	if err := os.WriteFile(filepath.Join(inner, "x.txt"), []byte("x"), 0o644); err != nil {
		t.Fatalf("write into the staged tree: %v", err)
	}
	if err := os.WriteFile(filepath.Join(staged, "file.txt"), []byte("x"), 0o644); err != nil {
		t.Fatalf("write the staged file: %v", err)
	}
	// A copy gives each directory the source's mode once its content is in place,
	// so a failed copy hands over a tree a plain removal could not empty.
	for _, locked := range []string{staged, inner} {
		if err := os.Chmod(locked, 0o555); err != nil {
			t.Fatalf("make %s read-only: %v", locked, err)
		}
	}
	t.Cleanup(func() {
		_ = os.Chmod(staged, 0o755)
		_ = os.Chmod(inner, 0o755)
	})

	if err := writableTree(root, "staged"); err != nil {
		t.Fatalf("writableTree(staged) = %v, want it to walk the tree", err)
	}
	for _, relative := range []string{"staged", "staged/inner"} {
		info, err := os.Stat(filepath.Join(directory, relative))
		if err != nil {
			t.Fatalf("stat %s: %v", relative, err)
		}
		if info.Mode().Perm()&0o700 != 0o700 {
			t.Fatalf("%s mode = %v, want the owner's write permission restored", relative, info.Mode().Perm())
		}
	}
	if err := writableTree(root, "missing"); err != nil {
		t.Fatalf("writableTree(missing) = %v, want no failure", err)
	}
	if err := writableTree(root, "staged/file.txt"); err != nil {
		t.Fatalf("writableTree(file) = %v, want no failure", err)
	}
}

// TestUnwritableDirectory__namesTheDirectoryThatBlocksARemoval checks the reason
// a delete and a move refuse before they start (FILE-C-5).
func TestUnwritableDirectory__namesTheDirectoryThatBlocksARemoval(t *testing.T) {
	directory := t.TempDir()
	opened := &volumeRoot{root: openRoot(t, directory), resolved: directory}
	if err := os.MkdirAll(filepath.Join(directory, "docs", "locked"), 0o755); err != nil {
		t.Fatalf("create the locked directory: %v", err)
	}
	if err := os.WriteFile(filepath.Join(directory, "docs", "a.txt"), []byte("x"), 0o644); err != nil {
		t.Fatalf("write docs/a.txt: %v", err)
	}
	if err := os.Chmod(filepath.Join(directory, "docs", "locked"), 0o555); err != nil {
		t.Fatalf("make docs/locked read-only: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(filepath.Join(directory, "docs", "locked"), 0o755) })

	blocking, rejected := unwritableDirectory(opened.root, opened, "docs/a.txt")
	if rejected != nil || blocking != "" {
		t.Fatalf("unwritableDirectory(file below a writable directory) = %q %+v, want no block", blocking, rejected)
	}
	blocking, rejected = unwritableDirectory(opened.root, opened, "docs/locked")
	if rejected != nil || blocking != "docs/locked" {
		t.Fatalf("unwritableDirectory(read-only directory) = %q %+v, want it named", blocking, rejected)
	}
	blocking, rejected = unwritableDirectory(opened.root, opened, "docs")
	if rejected != nil || blocking != "docs/locked" {
		t.Fatalf("unwritableDirectory(tree with a read-only child) = %q %+v, want the child named", blocking, rejected)
	}
	if _, rejected := unwritableDirectory(opened.root, opened, "missing"); rejected == nil {
		t.Fatalf("unwritableDirectory(missing) = no refusal, want the path reported")
	}
}

// TestSourceEmptiable__refusesAMoveThatWouldLeavePartOfTheSource checks the
// reason a move answers with before its copy lands (FILE-C-5).
func TestSourceEmptiable__refusesAMoveThatWouldLeavePartOfTheSource(t *testing.T) {
	directory := t.TempDir()
	opened := &volumeRoot{root: openRoot(t, directory), resolved: directory}
	if err := os.MkdirAll(filepath.Join(directory, "docs"), 0o755); err != nil {
		t.Fatalf("create docs: %v", err)
	}
	if err := os.WriteFile(filepath.Join(directory, "docs", "a.txt"), []byte("x"), 0o644); err != nil {
		t.Fatalf("write docs/a.txt: %v", err)
	}
	if rejected := sourceEmptiable(opened, "docs"); rejected != nil {
		t.Fatalf("a removable source was refused: %+v", rejected)
	}
	if err := os.Mkdir(filepath.Join(directory, "docs", "locked"), 0o555); err != nil {
		t.Fatalf("create the locked directory: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(filepath.Join(directory, "docs", "locked"), 0o755) })
	rejected := sourceEmptiable(opened, "docs")
	if rejected == nil || rejected.status != http.StatusConflict || rejected.code != CodePathNotRemovable {
		t.Fatalf("source with a read-only directory = %+v, want 409 %s", rejected, CodePathNotRemovable)
	}
	if !strings.Contains(rejected.message, "docs/locked") {
		t.Fatalf("refusal = %q, want it to name the blocking directory", rejected.message)
	}
	if !strings.Contains(rejected.message, "源与目标都未改动") {
		t.Fatalf("refusal = %q, want it to state that nothing changed", rejected.message)
	}
}

// TestUnavailableReason__namesEachPhase checks the reason a volume carries when
// its projection does not allow a browse (FILE-C-2).
func TestUnavailableReason__namesEachPhase(t *testing.T) {
	testCases := []struct {
		name   string
		volume v1beta1.Volume
		want   string
	}{
		{name: "bound", volume: v1beta1.Volume{Status: v1beta1.VolumeStatus{ObjectStatus: v1beta1.ObjectStatus{Phase: volumeapi.PhaseBound}}}, want: ""},
		{name: "pending", volume: v1beta1.Volume{Status: v1beta1.VolumeStatus{ObjectStatus: v1beta1.ObjectStatus{Phase: volumeapi.PhasePending}}},
			want: "卷尚未绑定：绑定完成后即可浏览"},
		{name: "lost with a node", volume: v1beta1.Volume{Status: v1beta1.VolumeStatus{
			ObjectStatus: v1beta1.ObjectStatus{Phase: volumeapi.PhaseLost}, Node: "node-a"}},
			want: "卷已丢失：绑定节点 node-a 失联超过确认窗口"},
		{name: "lost without a node", volume: v1beta1.Volume{Status: v1beta1.VolumeStatus{
			ObjectStatus: v1beta1.ObjectStatus{Phase: volumeapi.PhaseLost}}},
			want: "卷已丢失：卷数据所在节点失联超过确认窗口"},
		{name: "no phase yet", volume: v1beta1.Volume{}, want: "卷状态尚未观测到，暂不可浏览"},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			if got := unavailableReason(testCase.volume); got != testCase.want {
				t.Fatalf("unavailableReason(%s) = %q, want %q", testCase.name, got, testCase.want)
			}
		})
	}
}

// TestDirectoryRoots__refusesASegmentThatCouldStepOut checks the volume-to-
// directory mapping the deployment supplies.
func TestDirectoryRoots__refusesASegmentThatCouldStepOut(t *testing.T) {
	roots := DirectoryRoots{Base: filepath.Join(string(os.PathSeparator), "srv", "volumes")}
	directory, mounted := roots.Root("team", "docs")
	if !mounted || directory != filepath.Join(roots.Base, "team", "docs") {
		t.Fatalf("Root(team, docs) = %q %v, want the volume directory", directory, mounted)
	}
	for _, candidate := range []struct{ namespace, name string }{
		{namespace: "team", name: ".."},
		{namespace: "..", name: "docs"},
		{namespace: "team", name: "a/b"},
		{namespace: `team\evil`, name: "docs"},
		{namespace: "", name: "docs"},
	} {
		if directory, mounted := roots.Root(candidate.namespace, candidate.name); mounted {
			t.Fatalf("Root(%q, %q) = %q mounted, want a refusal", candidate.namespace, candidate.name, directory)
		}
	}
	if _, mounted := (DirectoryRoots{}).Root("team", "docs"); mounted {
		t.Fatalf("Root on an unmounted deployment = mounted, want a refusal")
	}
}

// TestBearerToken__readsOneBearerValue checks the one credential shape this
// service accepts: a single RFC 6750 Bearer value, with one or more spaces and
// the allowed token characters (KOSD-C-75, KOSD-C-131).
func TestBearerToken__readsOneBearerValue(t *testing.T) {
	testCases := []struct {
		values []string
		value  string
		ok     bool
	}{
		{values: []string{"Bearer abc123"}, value: "abc123", ok: true},
		{values: []string{"bearer abc123"}, value: "abc123", ok: true},
		{values: []string{"BEARER   abc123"}, value: "abc123", ok: true},
		{values: []string{"Bearer abc-._~+/=="}, value: "abc-._~+/==", ok: true},
		{values: []string{"Bearer "}, ok: false},
		{values: []string{"Bearer"}, ok: false},
		{values: []string{"Bearer =="}, ok: false},
		{values: []string{"Basic abc123"}, ok: false},
		{values: []string{"Bearer abc 123"}, ok: false},
		{values: []string{"Bearer abc\t123"}, ok: false},
		{values: []string{"Bearer abc=123"}, ok: false},
		{values: nil, ok: false},
		{values: []string{"Bearer a", "Bearer b"}, ok: false},
		{values: []string{"Bearer abc", "Bearer abc"}, ok: false},
	}
	for _, testCase := range testCases {
		value, ok := parseBearer(testCase.values)
		if ok != testCase.ok || value != testCase.value {
			t.Fatalf("parseBearer(%q) = %q %v, want %q %v", testCase.values, value, ok, testCase.value, testCase.ok)
		}
	}
}

// TestTransferLedger__drawsIdentitiesAndDropsTheOldestSettledSession checks the
// sessions one service keeps: an identity is unpredictable, and the bound drops
// a settled session oldest first instead of growing without limit (FILE-C-4).
func TestTransferLedger__drawsIdentitiesAndDropsTheOldestSettledSession(t *testing.T) {
	first, second := newTransferID(), newTransferID()
	if len(first) != 32 || first == second {
		t.Fatalf("newTransferID = %q and %q, want two distinct 32-character identities", first, second)
	}
	if _, err := hex.DecodeString(first); err != nil {
		t.Fatalf("newTransferID = %q, want hexadecimal: %v", first, err)
	}

	service := &Service{transfers: map[string]*transfer{}, now: func() time.Time { return time.Unix(0, 0) }}
	settled := &transfer{Transfer: Transfer{ID: "oldest", State: TransferStateCancelled,
		CreatedAt: time.Unix(10, 0)}}
	newer := &transfer{Transfer: Transfer{ID: "newer", State: TransferStateCompleted,
		CreatedAt: time.Unix(20, 0)}}
	running := &transfer{Transfer: Transfer{ID: "running", State: TransferStateOpen,
		CreatedAt: time.Unix(5, 0)}}
	for _, session := range []*transfer{settled, newer, running} {
		service.keepTransfer(session)
	}
	service.transfers["oldest"].Transfer.State = TransferStateCancelled
	service.transfers["newer"].Transfer.State = TransferStateCompleted
	if got := service.transfers["running"].state(); got != TransferStateOpen {
		t.Fatalf("running session state = %q, want %q", got, TransferStateOpen)
	}

	// Fill the ledger, then add one more: the oldest settled session makes room.
	for index := len(service.transfers); index < MaxTransfers; index++ {
		filler := &transfer{Transfer: Transfer{ID: fmt.Sprintf("filler-%d", index),
			State: TransferStateOpen, CreatedAt: time.Unix(int64(index), 0)}}
		service.transfers[filler.ID] = filler
	}
	// Only two settled sessions exist; the older one is the one dropped.
	service.keepTransfer(&transfer{Transfer: Transfer{ID: "latest", State: TransferStateOpen,
		CreatedAt: time.Unix(30, 0)}})
	if _, found := service.transfers["oldest"]; found {
		t.Fatalf("the oldest settled session stayed at the bound")
	}
	if _, found := service.transfers["newer"]; !found {
		t.Fatalf("a settled session newer than the dropped one was dropped")
	}
	if _, found := service.transfers["latest"]; !found {
		t.Fatalf("the session that reached the bound was not recorded")
	}

	// A session of another volume is not this volume's session.
	if _, rejected := service.lookupTransfer("team", "other", "newer"); rejected == nil {
		t.Fatalf("lookup of another volume's session = found, want a refusal")
	}
}

// TestDiscardStaging__leavesASessionWithoutBytesAlone checks the cleanup a
// settled session runs: a session that never staged anything is not reported as
// a removal failure.
func TestDiscardStaging__leavesASessionWithoutBytesAlone(t *testing.T) {
	directory := t.TempDir()
	opened := &volumeRoot{root: openRoot(t, directory), resolved: directory}
	service := &Service{transfers: map[string]*transfer{}}
	unstaged := &transfer{}
	service.discardStaging(opened, unstaged)

	staged := &transfer{staging: StagingDir + "/abc.part"}
	if err := os.MkdirAll(filepath.Join(directory, StagingDir), 0o700); err != nil {
		t.Fatalf("create the staging area: %v", err)
	}
	if err := os.WriteFile(filepath.Join(directory, staged.staging), []byte("x"), 0o644); err != nil {
		t.Fatalf("write the staged file: %v", err)
	}
	service.discardStaging(opened, staged)
	if _, err := os.Stat(filepath.Join(directory, staged.staging)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the staged file stayed after the cleanup: %v", err)
	}
	// A second cleanup of the same session is not a failure.
	service.discardStaging(opened, staged)
}

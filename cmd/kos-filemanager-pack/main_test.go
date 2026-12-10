package main

// The cases below drive the packing command's one entry point: the artifact and
// its digest land in the output directory, and an origin or an output the host
// will not accept is refused before anything is written (KOSD-C-17, SDK-C-4).

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsic404/kos-sdk/packaging"

	"github.com/tsic404/kos-filemanager/pkg/product"
)

// packagingNames are the two files one pack run writes.
func packagingNames() (archive, digest string) {
	base := product.Identifier + "-" + product.Version
	return base + ".tar.gz", base + ".digest"
}

// TestRun__writesTheArchiveAndItsDigestBesideTheOutput checks the artifact an
// install request names: the archive verifies against the digest the same run
// writes, and both files sit in the output directory.
func TestRun__writesTheArchiveAndItsDigestBesideTheOutput(t *testing.T) {
	out := filepath.Join(t.TempDir(), "dist")
	if err := run(product.DefaultEntryOrigin, out); err != nil {
		t.Fatalf("run = %v, want the package written", err)
	}
	archiveName, digestName := packagingNames()
	archive, err := os.ReadFile(filepath.Join(out, archiveName))
	if err != nil {
		t.Fatalf("read the package archive: %v", err)
	}
	digestText, err := os.ReadFile(filepath.Join(out, digestName))
	if err != nil {
		t.Fatalf("read the digest: %v", err)
	}
	packed, _, err := product.Build(product.DefaultEntryOrigin)
	if err != nil {
		t.Fatalf("build the package: %v", err)
	}
	if got := strings.TrimSpace(string(digestText)); got != packed.Digest.String() {
		t.Fatalf("digest = %q, want the digest covering this package %q", got, packed.Digest)
	}
	if _, err := packaging.Verify(archive, packed.Digest); err != nil {
		t.Fatalf("verify the written archive: %v", err)
	}

	// A second run into the same directory replaces both files rather than
	// failing on the ones already there.
	if err := run(product.DefaultEntryOrigin, out); err != nil {
		t.Fatalf("second run = %v, want the package rewritten", err)
	}
}

// TestRun__refusesAnOriginThatIsNotAnOriginAlone checks the build input: the
// window's entry address lives on an absolute https origin, so anything else is
// refused before a package is packed.
func TestRun__refusesAnOriginThatIsNotAnOriginAlone(t *testing.T) {
	for _, origin := range []string{
		"http://files.example.test",
		"https://files.example.test/window",
		"https://user:secret@files.example.test",
		"files.example.test",
	} {
		out := filepath.Join(t.TempDir(), "dist")
		err := run(origin, out)
		if err == nil {
			t.Fatalf("run(%q) = no error, want a refusal", origin)
		}
		if !strings.Contains(err.Error(), "KOSD-C-73") {
			t.Fatalf("run(%q) = %v, want the refusal to cite the entry rule", origin, err)
		}
		if _, statErr := os.Stat(out); !os.IsNotExist(statErr) {
			t.Fatalf("run(%q) wrote into the output directory anyway: %v", origin, statErr)
		}
	}
}

// TestRun__refusesAnOutputTheHostWillNotCreate checks the write failure: an
// output directory below a file is reported instead of being reported as a
// packed package.
func TestRun__refusesAnOutputTheHostWillNotCreate(t *testing.T) {
	blocker := filepath.Join(t.TempDir(), "not-a-directory")
	if err := os.WriteFile(blocker, []byte("x"), 0o644); err != nil {
		t.Fatalf("write the blocker file: %v", err)
	}
	if err := run(product.DefaultEntryOrigin, filepath.Join(blocker, "dist")); err == nil {
		t.Fatalf("run with an output below a file = no error, want a refusal")
	}
}

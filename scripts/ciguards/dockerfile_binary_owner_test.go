package ciguards

import (
	"os"
	"path/filepath"
	"regexp"
	"testing"
)

// binaryCopy matches the runtime stage's COPY of the built server binary.
var binaryCopy = regexp.MustCompile(`(?m)^COPY\s+--from=builder\b([^\n]*)\s/out/ovumcy\s+/app/ovumcy\s*$`)

// TestRuntimeBinaryIsNotOwnedByTheRuntimeUser pins OVW-021: the binary is
// root-owned and not writable by uid 10001, so code running as the app user
// in a container without a read-only root filesystem cannot overwrite it.
func TestRuntimeBinaryIsNotOwnedByTheRuntimeUser(t *testing.T) {
	content, err := os.ReadFile(filepath.Join(repoRoot(t), "Dockerfile"))
	if err != nil {
		t.Fatalf("read Dockerfile: %v", err)
	}
	matches := binaryCopy.FindAllSubmatch(content, -1)
	if len(matches) != 1 {
		t.Fatalf("found %d COPY lines for /out/ovumcy -> /app/ovumcy, want exactly 1", len(matches))
	}
	flags := string(matches[0][1])
	if !regexp.MustCompile(`--chown=0:0\b`).MatchString(flags) || !regexp.MustCompile(`--chmod=0?755\b`).MatchString(flags) {
		t.Fatalf("the binary COPY flags are %q; want --chown=0:0 --chmod=0755 so the runtime uid cannot rewrite /app/ovumcy", flags)
	}
}

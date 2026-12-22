package ciguards

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// TestASVS_V15_1_2_RuntimeImageListsTheSystemPackagesItShips pins OVW-032: the
// scratch runtime image carries an apk database holding exactly the two Alpine
// packages it copies in, plus the base image's os-release, so an SBOM generator
// or image scanner reports tzdata and ca-certificates with their versions. A
// database cut from the whole base image would report packages the image does
// not contain; none at all would leave both invisible.
func TestASVS_V15_1_2_RuntimeImageListsTheSystemPackagesItShips(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join(repoRoot(t), "Dockerfile"))
	if err != nil {
		t.Fatalf("read Dockerfile: %v", err)
	}
	content := strings.ReplaceAll(string(raw), "\r\n", "\n")

	for _, want := range []string{
		"COPY --from=runtime-assets /out/apk/installed /lib/apk/db/installed\n",
		"COPY --from=runtime-assets /etc/os-release /etc/os-release\n",
	} {
		if !strings.Contains(content, want) {
			t.Errorf("the runtime stage lacks %q", strings.TrimSpace(want))
		}
	}
	if strings.Contains(content, "COPY --from=runtime-assets /lib/apk/db") {
		t.Errorf("the runtime stage copies the base image's whole apk database, which lists packages the image does not carry")
	}

	filter := regexp.MustCompile(`awk '[^']*/\(\^\|\\n\)P:\(tzdata\|ca-certificates\)\\n/' /lib/apk/db/installed > /out/apk/installed`)
	if !filter.MatchString(content) {
		t.Errorf("the runtime-assets stage does not cut the installed database down to the tzdata and ca-certificates stanzas")
	}
	if !strings.Contains(content, `[ "$(grep -c '^P:' /out/apk/installed)" -eq 2 ]`) {
		t.Errorf("the cut database is not checked to hold exactly two packages, so an empty cut would build green")
	}
}

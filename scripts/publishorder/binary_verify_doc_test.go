package publishorder

import (
	"strings"
	"testing"

	"github.com/ovumcy/ovumcy-web/scripts/workflowfile"
)

// release-binaries.yml runs on workflow_run, from main, so its build provenance
// records refs/heads/main and cannot name the tag: `--source-ref refs/tags/...`
// would refuse every genuine archive. What ties an archive to its release is
// GitHub's release attestation, which lists each asset by digest.
func TestTheDocumentedBinaryVerificationBindsTheArchiveToItsRelease(t *testing.T) {
	text := workflowfile.Read(t, "README.md")
	for _, pin := range []string{
		`gh release verify-asset "$TAG" "ovumcy_${TAG}_linux_amd64.tar.gz" --repo ovumcy/ovumcy-web`,
		`--signer-workflow ovumcy/ovumcy-web/.github/workflows/release-binaries.yml`,
	} {
		if !strings.Contains(text, pin) {
			t.Errorf("README.md no longer carries %s, so a renamed archive from another release passes the documented check", pin)
		}
	}
	if strings.Contains(text, "ovumcy_<tag>_linux_amd64.tar.gz --repo") {
		t.Error("README.md verifies the archive by a placeholder name without binding it to the release")
	}
}

package publishorder

import (
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/ovumcy/ovumcy-web/scripts/workflowfile"
)

const binariesWorkflow = ".github/workflows/release-binaries.yml"

// TestBinaryProvenanceIsBoundToTheTagRun holds the trigger the binary
// attestation's certificate depends on. A `workflow_run` trigger runs on the
// default branch, so the certificate recorded `refs/heads/main` as the source
// ref and the main tip as the commit; a reusable workflow called from the tag
// push's own run, and a dispatch at the tag, both record the tag and the tagged
// commit. The workflow starts in those two ways alone, and reads the tag from
// its own run's context: never from a triggering run's payload, and never from
// an input, which could name a tag other than the one the certificate records.
func TestBinaryProvenanceIsBoundToTheTagRun(t *testing.T) {
	text := workflowfile.Read(t, binariesWorkflow)
	onBlock := regexp.MustCompile(`(?s)\non:\n(.*?)\npermissions:`).FindStringSubmatch(text)
	if onBlock == nil {
		t.Fatalf("%s: found no `on:` block ahead of the top-level permissions", binariesWorkflow)
	}
	if got := strings.TrimSpace(onBlock[1]); got != "workflow_call:\n  workflow_dispatch:" {
		t.Errorf("%s triggers on %q; it must be `workflow_call:` and an input-free `workflow_dispatch:` alone, or its run can be one whose certificate records another ref than the tag it builds", binariesWorkflow, got)
	}
	for _, code := range nonCommentLines(text) {
		if strings.Contains(code, "workflow_run") {
			t.Errorf("%s still reads the triggering run (%q), which is the default-branch trigger this workflow left", binariesWorkflow, strings.TrimSpace(code))
		}
	}
	for job, wants := range map[string][]string{
		"image": {
			"RELEASE_TAG: ${{ github.ref_name }}",
			"REF_TYPE: ${{ github.ref_type }}",
			"RUN_EVENT: ${{ github.event_name }}",
			"RUN_SHA: ${{ github.sha }}",
		},
		"build":   {"RELEASE_TAG: ${{ github.ref_name }}", "RUN_SHA: ${{ github.sha }}"},
		"release": {"RELEASE_TAG: ${{ github.ref_name }}"},
	} {
		block := workflowfile.Job(t, binariesWorkflow, job)
		for _, want := range wants {
			if !strings.Contains(block, want) {
				t.Errorf("%s, job %s no longer carries %q", binariesWorkflow, job, want)
			}
		}
	}
}

// TestOnlyTheAttestJobOfTheBinariesCanMintAnIdentityToken keeps each token to
// its job in the reusable workflow, whatever the calling job grants.
func TestOnlyTheAttestJobOfTheBinariesCanMintAnIdentityToken(t *testing.T) {
	text := workflowfile.Read(t, binariesWorkflow)
	var withToken, withWrite []string
	for _, header := range workflowfile.JobHeaders(t, binariesWorkflow, text) {
		name := strings.TrimSuffix(strings.TrimSpace(header), ":")
		block := workflowfile.Job(t, binariesWorkflow, name)
		// The caller's ceiling only bounds: a job with no block of its own
		// would inherit it, contents write included.
		if !strings.Contains(block, "\n    permissions:\n") {
			t.Errorf("%s, job %s declares no permissions block of its own, so it inherits the caller's ceiling", binariesWorkflow, name)
		}
		if strings.Contains(block, "id-token: write") || strings.Contains(block, "attestations: write") {
			withToken = append(withToken, name)
		}
		if strings.Contains(block, "contents: write") {
			withWrite = append(withWrite, name)
		}
	}
	sort.Strings(withToken)
	if strings.Join(withToken, ",") != "attest" {
		t.Errorf("%s: jobs holding id-token or attestations write: %v, want exactly [attest]", binariesWorkflow, withToken)
	}
	if strings.Join(withWrite, ",") != "release" {
		t.Errorf("%s: jobs holding contents write: %v, want exactly [release]", binariesWorkflow, withWrite)
	}
	release := workflowfile.Job(t, binariesWorkflow, "release")
	if !strings.Contains(release, "--draft --verify-tag") {
		t.Errorf("%s, job release no longer creates the release as a draft against an existing tag", binariesWorkflow)
	}
}

// TestTheTagRunCallsTheBinariesOnlyAfterThePublishAndTheMirror reads the call
// site. The binaries wait for the image publish and the verified mirror, each
// judged by name, and run only on a tag push: ci.yml calls this workflow for
// `main` too, where the run's ref is a branch.
func TestTheTagRunCallsTheBinariesOnlyAfterThePublishAndTheMirror(t *testing.T) {
	job := workflowfile.Job(t, publishWorkflow, "release-binaries")
	if !strings.Contains(job, "uses: ./.github/workflows/release-binaries.yml\n") {
		t.Errorf("%s, job release-binaries no longer calls %s", publishWorkflow, binariesWorkflow)
	}
	// ci.yml's ceiling for this workflow carries `contents: write` for this
	// call alone; any other job asking for it, or inheriting the ceiling, would
	// receive it on the main path.
	for _, header := range workflowfile.JobHeaders(t, publishWorkflow, workflowfile.Read(t, publishWorkflow)) {
		name := strings.TrimSuffix(strings.TrimSpace(header), ":")
		block := workflowfile.Job(t, publishWorkflow, name)
		if !strings.Contains(block, "\n    permissions:\n") && !strings.Contains(block, "\n    permissions: {}\n") {
			t.Errorf("%s, job %s declares no permissions block of its own, so it inherits the caller's ceiling", publishWorkflow, name)
		}
		if strings.Contains(block, "contents: write") != (name == "release-binaries") {
			t.Errorf("%s, job %s: `contents: write` must belong to release-binaries alone", publishWorkflow, name)
		}
	}
	needs, err := workflowfile.JobNeeds(job)
	if err != nil {
		t.Fatalf("%s, job release-binaries: %v", publishWorkflow, err)
	}
	sort.Strings(needs)
	if strings.Join(needs, ",") != "approve-release,publish,verify-mirror" {
		t.Errorf("%s, job release-binaries needs %v, want approve-release, publish and verify-mirror", publishWorkflow, needs)
	}
	condition, err := workflowfile.JobCondition(job)
	if err != nil {
		t.Fatalf("%s, job release-binaries: %v", publishWorkflow, err)
	}
	condition = workflowfile.WithoutSpaces(condition)
	for _, want := range []string{
		"!cancelled()",
		"github.event_name=='push'",
		"github.ref_type=='tag'",
		"needs.approve-release.result=='success'",
		"needs.publish.result=='success'",
		"needs.verify-mirror.result=='success'",
	} {
		if !strings.Contains(condition, workflowfile.WithoutSpaces(want)) {
			t.Errorf("%s, job release-binaries: the condition %q lacks %s", publishWorkflow, condition, want)
		}
	}
}

// TestTheBinaryVerificationCommandPinsTheTagAndItsCommit reads the command
// README.md and SECURITY.md give for the release archives. The certificate
// records the tag as the source ref and the tagged commit as the source
// digest, so the command must pin both, with the commit guarded against an
// empty lookup (an empty value is read as no constraint).
func TestTheBinaryVerificationCommandPinsTheTagAndItsCommit(t *testing.T) {
	for _, document := range []string{"README.md", "SECURITY.md"} {
		t.Run(document, func(t *testing.T) {
			text := workflowfile.Read(t, document)
			for _, pin := range []string{
				`--signer-workflow ovumcy/ovumcy-web/.github/workflows/release-binaries.yml`,
				`--source-ref "refs/tags/$TAG" --source-digest "${SHA:?}"`,
			} {
				at := strings.Index(text, "gh attestation verify \"ovumcy_${TAG}_linux_amd64.tar.gz\"")
				if at < 0 {
					t.Fatalf("%s no longer carries the archive's `gh attestation verify` command", document)
				}
				if !strings.Contains(text[at:], pin) {
					t.Errorf("%s: the archive's verify command no longer pins %s, so a binary attested for another ref or for main passes", document, pin)
				}
			}
		})
	}
}

func nonCommentLines(text string) []string {
	var lines []string
	for _, line := range strings.Split(text, "\n") {
		if !strings.HasPrefix(strings.TrimSpace(line), "#") {
			lines = append(lines, line)
		}
	}
	return lines
}

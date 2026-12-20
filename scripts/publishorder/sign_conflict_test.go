package publishorder

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/ovumcy/ovumcy-web/scripts/workflowfile"
)

const (
	conflictRef = "refs/tags/v9.9.9"
	conflictSHA = "0123456789abcdef0123456789abcdef01234567"
)

// conflictCosign shadows `cosign` for the Rekor 409 branch: the first
// `conflicts` calls of `verb` answer 409 (or every one prints failWith), and a
// read-back by `readBack` answers its verdict. Every call is logged.
func conflictCosign(log, verb, readBack string, conflicts int, verifies bool, failWith string) string {
	verdict := "1"
	if verifies {
		verdict = "0"
	}
	// The step pipes the signing call into `tee`, so the shim runs in a
	// subshell and counts its calls in the log rather than in a variable.
	return strings.Join([]string{
		`cosign() {`,
		`  printf '%s\n' "$*" >> ` + shellQuote(log),
		`  local calls`,
		`  case "$1" in`,
		`    ` + verb + `)`,
		`      calls=$(grep -c '^` + verb + ` ' ` + shellQuote(log) + `)`,
		`      if [ -n ` + shellQuote(failWith) + ` ]; then echo ` + shellQuote(failWith) + ` >&2; return 1; fi`,
		`      if [ "$calls" -le ` + strconv.Itoa(conflicts) + ` ]; then echo ` + shellQuote(rekorConflict) + ` >&2; return 1; fi ;;`,
		`    ` + readBack + `) return ` + verdict + ` ;;`,
		`  esac`,
		`}`,
	}, "\n")
}

type conflictCase struct {
	name string
	// conflicts is how many signing calls answer 409; verifies says whether
	// the read-back after a 409 finds a signature by this workflow.
	conflicts   int
	verifies    bool
	failWith    string
	wantSigns   int
	wantReads   int
	wantRefusal string
}

var conflictCases = []conflictCase{
	{name: "a 409 whose signature landed", conflicts: 1, verifies: true, wantSigns: 1, wantReads: 1},
	{name: "a 409 whose signature did not land is signed again", conflicts: 1, wantSigns: 2, wantReads: 1},
	{name: "a 409 on every attempt", conflicts: 99, wantSigns: 3, wantReads: 3, wantRefusal: "hit a transparency-log conflict three times"},
	{name: "another error is not asked again", failWith: "Error: signing: fetching ID token: 403 Forbidden", wantSigns: 1, wantRefusal: "not on a transparency-log conflict"},
}

// judgeConflict holds the counts and the verdict of one conflict case; each
// read-back line must carry every needle.
func judgeConflict(t *testing.T, testCase conflictCase, output []byte, err error, calls, verb, readBack string, needles []string) {
	t.Helper()

	var signs, reads []string
	for _, line := range strings.Split(calls, "\n") {
		switch {
		case strings.HasPrefix(line, verb+" "):
			signs = append(signs, line)
		case strings.HasPrefix(line, readBack+" "):
			reads = append(reads, line)
		}
	}
	if len(signs) != testCase.wantSigns {
		t.Errorf("the step ran `cosign %s` %d time(s), want %d:\n%s", verb, len(signs), testCase.wantSigns, calls)
	}
	if len(reads) != testCase.wantReads {
		t.Errorf("the step ran `cosign %s` %d time(s), want %d:\n%s", readBack, len(reads), testCase.wantReads, calls)
	}
	for _, line := range reads {
		for _, needle := range needles {
			if !strings.Contains(line, needle) {
				t.Errorf("a read-back after a 409 does not carry %q: %s", needle, line)
			}
		}
	}

	if testCase.wantRefusal != "" {
		if err == nil {
			t.Fatalf("the step passed what it must refuse:\n%s", output)
		}
		if !strings.Contains(string(output), "::error::") || !strings.Contains(string(output), testCase.wantRefusal) {
			t.Errorf("the step refused without saying %q in an ::error:: line:\n%s", testCase.wantRefusal, output)
		}
		return
	}
	if err != nil {
		t.Fatalf("the step failed: %v\n%s", err, output)
	}
}

// TestTheImageSignStepAnswersARekorConflictByReadingTheSignatureBack holds the
// 409 branch of `Sign the pushed digest`: a conflict is settled by a
// `cosign verify` under the pinned identity and issuer, a signature that is not
// there is issued again within the bound, and only a conflict is asked again.
func TestTheImageSignStepAnswersARekorConflictByReadingTheSignatureBack(t *testing.T) {
	job := workflowfile.Job(t, publishWorkflow, publishJob)
	bash := requireBash(t)
	script := stepScript(t, job, signStep)
	image := imageName + "@" + digest
	needles := []string{
		`--certificate-identity-regexp ^https://github\.com/ovumcy/ovumcy-web/\.github/workflows/docker-image\.yml@`,
		"--certificate-oidc-issuer https://token.actions.githubusercontent.com",
		image,
	}

	for _, testCase := range conflictCases {
		t.Run(testCase.name, func(t *testing.T) {
			log := filepath.ToSlash(filepath.Join(t.TempDir(), "cosign.log"))
			preamble := conflictCosign(log, "sign", "verify", testCase.conflicts, testCase.verifies, testCase.failWith)

			command := runBashScript(t, bash, job, signStep, preamble+"\n"+script)
			command.Env = append(os.Environ(),
				"IMAGE_DIGEST="+image,
				"GITHUB_REPOSITORY=ovumcy/ovumcy-web",
				"GITHUB_OUTPUT="+filepath.ToSlash(filepath.Join(t.TempDir(), "output")),
				"RUNNER_TEMP="+filepath.ToSlash(t.TempDir()),
			)
			output, err := command.CombinedOutput()
			judgeConflict(t, testCase, output, err, readLog(t, log), "sign", "verify", needles)
		})
	}
}

// TestTheSBOMAttestStepAnswersARekorConflictByReadingTheAttestationBack is the
// same branch on the SBOM attestation, whose read-back is also pinned to this
// run's ref and commit.
func TestTheSBOMAttestStepAnswersARekorConflictByReadingTheAttestationBack(t *testing.T) {
	job := workflowfile.Job(t, publishWorkflow, publishJob)
	bash := requireBash(t)
	script := stepScript(t, job, sbomAttestStep)
	needles := []string{
		"--type spdxjson",
		"--certificate-identity-regexp " + identityRegexp,
		"--certificate-oidc-issuer https://token.actions.githubusercontent.com",
		"--certificate-github-workflow-ref " + conflictRef,
		"--certificate-github-workflow-sha " + conflictSHA,
		imageName + "@" + amd64Digest,
	}

	for _, testCase := range conflictCases {
		t.Run(testCase.name, func(t *testing.T) {
			stubs, _, log := sbomStubs(t, `{"linux/amd64":`+sbomDocument(2)+`}`, platformIndex("linux/amd64"), 0, "")
			preamble := stubs + "\n" + conflictCosign(log, "attest", "verify-attestation", testCase.conflicts, testCase.verifies, testCase.failWith)

			command := runBashScript(t, bash, job, sbomAttestStep, preamble+"\n"+script)
			command.Env = append(os.Environ(),
				"IMAGE_NAME="+imageName,
				"IMAGE_DIGEST="+imageName+"@"+digest,
				"IMAGE_PLATFORMS=linux/amd64",
				"RUNNER_TEMP="+filepath.ToSlash(t.TempDir()),
				"IDENTITY_REGEXP="+identityRegexp,
				"RUN_REF="+conflictRef,
				"RUN_SHA="+conflictSHA,
			)
			output, err := command.CombinedOutput()
			judgeConflict(t, testCase, output, err, readLog(t, log), "attest", "verify-attestation", needles)
		})
	}

	t.Run("an empty pin is refused before anything is attested", func(t *testing.T) {
		stubs, _, log := sbomStubs(t, `{"linux/amd64":`+sbomDocument(2)+`}`, platformIndex("linux/amd64"), 0, "")
		command := runBashScript(t, bash, job, sbomAttestStep, stubs+"\n"+script)
		command.Env = append(os.Environ(),
			"IMAGE_NAME="+imageName,
			"IMAGE_DIGEST="+imageName+"@"+digest,
			"IMAGE_PLATFORMS=linux/amd64",
			"RUNNER_TEMP="+filepath.ToSlash(t.TempDir()),
			"IDENTITY_REGEXP=",
			"RUN_REF="+conflictRef,
			"RUN_SHA="+conflictSHA,
		)
		output, err := command.CombinedOutput()
		if err == nil || !strings.Contains(string(output), "cosign reads an empty one as no constraint") {
			t.Fatalf("the step ran with an empty identity pattern:\n%s", output)
		}
		if calls := readLog(t, log); calls != "" {
			t.Errorf("the step reached cosign with an empty pin:\n%s", calls)
		}
	})
}

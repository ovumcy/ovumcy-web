package publishorder

import (
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/ovumcy/ovumcy-web/scripts/workflowfile"
)

var (
	driftRelease = "sha256:" + strings.Repeat("a", 64) // signed by v2.1.0, the highest stable tag
	driftOlder   = "sha256:" + strings.Repeat("b", 64) // signed by v2.0.0
	driftMain    = "sha256:" + strings.Repeat("c", 64) // signed by refs/heads/main
	driftOther   = "sha256:" + strings.Repeat("d", 64) // also signed by refs/heads/main, another build
)

// driftShims returns `gh`, `sleep`, `docker` and `cosign` as shell functions.
// gh lists GH_REFS (or fails on GH_FAIL) for scripts/ci/highest-stable-tag.sh,
// which runs in a child bash and so sees them exported. docker resolves an
// `image:alias` from RESOLVES (`image:alias=digest` pairs); cosign accepts a
// digest only when SIGNED (`digest=ref` pairs) names the ref that signed it and
// that ref's identity matches the pattern asked for — the step's own regex,
// matched for real. The first DOCKER_THROTTLES and COSIGN_THROTTLES calls
// answer with a registry's rate limit instead.
func driftShims() string {
	return strings.Join([]string{
		`docker_count="$(mktemp)"; printf 0 > "$docker_count"`,
		`cosign_count="$(mktemp)"; printf 0 > "$cosign_count"`,
		`bump() { printf '%s' "$(( $(cat "$1") + 1 ))" > "$1"; cat "$1"; }`,
		`gh() { [ -z "${GH_FAIL:-}" ] || return 1; printf '%s\n' $GH_REFS; }`,
		`sleep() { printf 'SLEEP %s\n' "$*" >&2; }`,
		highestTagExports,
		`docker() {`,
		`  printf 'RESOLVE %s\n' "$4" >&2`,
		`  if [ "$(bump "$docker_count")" -le "${DOCKER_THROTTLES:-0}" ]; then printf 'ERROR: unexpected status from GET request to https://%s/manifests/x: 429 Too Many Requests\n' "$4" >&2; return 1; fi`,
		`  local pair`,
		`  for pair in $RESOLVES; do [ "${pair%%=*}" = "$4" ] && { printf '%s\n' "${pair#*=}"; return 0; }; done`,
		`  printf 'ERROR: %s: not found\n' "$4" >&2; return 1`,
		`}`,
		`cosign() {`,
		`  printf 'COSIGN %s\n' "$*" >&2`,
		`  if [ "$(bump "$cosign_count")" -le "${COSIGN_THROTTLES:-0}" ]; then printf 'Error: GET https://index.docker.io/v2/: TOOMANYREQUESTS: rate limit\n' >&2; return 1; fi`,
		`  local digest="${2##*@}" pair ref=""`,
		`  for pair in $SIGNED; do [ "${pair%%=*}" = "$digest" ] && ref="${pair#*=}"; done`,
		`  if [ -n "$ref" ] && [[ "https://github.com/ovumcy/ovumcy-web/.github/workflows/docker-image.yml@${ref}" =~ $4 ]]; then return 0; fi`,
		`  printf 'Error: no matching signatures: none of the expected identities matched\n' >&2; return 1`,
		`}`,
	}, "\n")
}

func driftResolves(ghcrLatest, hubLatest, ghcrMain, hubMain string) string {
	var pairs []string
	for _, entry := range [][2]string{
		{"ghcr.io/ovumcy/ovumcy-web:latest", ghcrLatest},
		{"docker.io/ovumcy/ovumcy-web:latest", hubLatest},
		{"ghcr.io/ovumcy/ovumcy-web:main", ghcrMain},
		{"docker.io/ovumcy/ovumcy-web:main", hubMain},
	} {
		if entry[1] != "" {
			pairs = append(pairs, entry[0]+"="+entry[1])
		}
	}
	return strings.Join(pairs, " ")
}

// TestTheDriftCheckRefusesEveryDriftItNames runs the nightly step against the
// shims above. Each refusal is a drift an operator's own check would hit —
// latest moved back to an older signed release included, which a pattern
// accepting any release tag let through — and each fires with its own words.
func TestTheDriftCheckRefusesEveryDriftItNames(t *testing.T) {
	bash := requireBash(t)
	job := workflowfile.Job(t, driftWorkflow, driftJob)
	script := stepScript(t, job, driftStep)
	healthy := driftResolves(driftRelease, driftRelease, driftMain, driftMain)

	for _, testCase := range []struct {
		name        string
		env         []string
		wantCosign  int
		wantRefusal string
	}{
		{name: "every alias verifies and agrees", wantCosign: 4},
		{name: "latest moved back to an older release on both registries", env: []string{"RESOLVES=" + driftResolves(driftOlder, driftOlder, driftMain, driftMain)}, wantCosign: 4, wantRefusal: "does not verify as signed by v2.1.0"},
		{name: "latest moved back on the mirror alone", env: []string{"RESOLVES=" + driftResolves(driftRelease, driftOlder, driftMain, driftMain)}, wantCosign: 4, wantRefusal: "latest names " + driftRelease + " on GHCR and " + driftOlder + " on Docker Hub"},
		{name: "latest signed by a ref the dots must not match", env: []string{"SIGNED=" + driftRelease + "=refs/tags/v2x1x0 " + driftMain + "=refs/heads/main"}, wantCosign: 4, wantRefusal: "does not verify as signed by v2.1.0"},
		{name: "latest signed by a pre-release of the highest tag", env: []string{"SIGNED=" + driftRelease + "=refs/tags/v2.1.0-rc.1 " + driftMain + "=refs/heads/main"}, wantCosign: 4, wantRefusal: "does not verify as signed by v2.1.0"},
		{name: "latest signed by a tag that ends like the highest", env: []string{"SIGNED=" + driftRelease + "=refs/tags/v12.1.0 " + driftMain + "=refs/heads/main"}, wantCosign: 4, wantRefusal: "does not verify as signed by v2.1.0"},
		{name: "a higher release was tagged and latest stayed behind", env: []string{"GH_REFS=refs/tags/v2.0.0 refs/tags/v2.1.0 refs/tags/v2.10.0"}, wantCosign: 4, wantRefusal: "does not verify as signed by v2.10.0"},
		{name: "the mirror's main is another build", env: []string{"RESOLVES=" + driftResolves(driftRelease, driftRelease, driftMain, driftOther), "SIGNED=" + driftRelease + "=refs/tags/v2.1.0 " + driftMain + "=refs/heads/main " + driftOther + "=refs/heads/main"}, wantCosign: 4, wantRefusal: "main names " + driftMain + " on GHCR and " + driftOther + " on Docker Hub"},
		{name: "main is not signed by this workflow", env: []string{"SIGNED=" + driftRelease + "=refs/tags/v2.1.0"}, wantCosign: 4, wantRefusal: "main resolves to " + driftMain + ", which does not verify under"},
		{name: "main is signed by a tag run", env: []string{"SIGNED=" + driftRelease + "=refs/tags/v2.1.0 " + driftMain + "=refs/tags/v2.1.0"}, wantCosign: 4, wantRefusal: "which does not verify under"},
		{name: "an alias does not resolve", env: []string{"RESOLVES=" + driftResolves(driftRelease, driftRelease, driftMain, "")}, wantCosign: 3, wantRefusal: "docker.io/ovumcy/ovumcy-web:main could not be resolved anonymously"},
		{name: "an alias resolves to no digest", env: []string{"RESOLVES=" + driftResolves(driftRelease, driftRelease, driftMain, "sha256:a/../x")}, wantCosign: 3, wantRefusal: "could not be resolved anonymously to a digest"},
		{name: "a resolve is throttled, then answers", env: []string{"DOCKER_THROTTLES=" + strconv.Itoa(rateLimitAttempts-1)}, wantCosign: 4},
		{name: "a resolve is throttled throughout", env: []string{"DOCKER_THROTTLES=" + strconv.Itoa(rateLimitAttempts)}, wantCosign: 3, wantRefusal: "the registry's rate limit held through"},
		{name: "a verify is throttled, then answers", env: []string{"COSIGN_THROTTLES=" + strconv.Itoa(rateLimitAttempts-1)}, wantCosign: 4 + rateLimitAttempts - 1},
		{name: "a verify is throttled throughout", env: []string{"COSIGN_THROTTLES=" + strconv.Itoa(rateLimitAttempts)}, wantCosign: 3 + rateLimitAttempts, wantRefusal: "could not be verified: the registry's rate limit held"},
		{name: "the tag listing cannot be read", env: []string{"GH_FAIL=1"}, wantRefusal: "ended with status 2"},
		{name: "no stable release tag exists", env: []string{"GH_REFS=refs/tags/v2.1.0-rc.1"}, wantRefusal: "has no stable release tag"},
		{name: "a repository name the pattern cannot escape", env: []string{"GITHUB_REPOSITORY=ovumcy/ovumcy+web"}, wantRefusal: "cannot be pinned"},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			command := runBashScript(t, bash, job, driftStep, driftShims()+"\n"+script)
			command.Env = append(os.Environ(),
				"GITHUB_REPOSITORY=ovumcy/ovumcy-web",
				"GH_REFS=refs/tags/v2.0.0 refs/tags/v2.1.0 refs/tags/v2.1.0-rc.1",
				"RESOLVES="+healthy,
				"SIGNED="+driftRelease+"=refs/tags/v2.1.0 "+driftOlder+"=refs/tags/v2.0.0 "+driftMain+"=refs/heads/main",
				"RATE_LIMIT_ATTEMPTS="+strconv.Itoa(rateLimitAttempts), "RATE_LIMIT_DELAY_SECONDS=1",
			)
			command.Env = append(command.Env, testCase.env...)
			output, err := command.CombinedOutput()
			text := string(output)

			if got := strings.Count(text, "COSIGN verify "); got != testCase.wantCosign {
				t.Errorf("the step ran cosign verify %d time(s), want %d:\n%s", got, testCase.wantCosign, text)
			}
			if testCase.wantRefusal != "" {
				if err == nil {
					t.Fatalf("the step passed a drift it should have refused:\n%s", text)
				}
				requireRefusalReason(t, text, testCase.wantRefusal)
				return
			}
			if err != nil {
				t.Fatalf("the step refused healthy aliases: %v\n%s", err, text)
			}
		})
	}
}

// TestReleaseBinariesWaitForTheVerifiedMirror runs the release-binaries step
// that asks the Docker Image run for its `verify-mirror` job. Binaries are
// built only when that job, in the run's latest attempt, concluded success
// exactly once: absent, skipped, failed, unreadable or ambiguous all hold them.
func TestReleaseBinariesWaitForTheVerifiedMirror(t *testing.T) {
	const (
		workflow = ".github/workflows/release-binaries.yml"
		jobName  = "build"
		step     = "Refuse a run whose Docker Hub mirror did not verify"
	)
	bash := requireBash(t)
	job := workflowfile.Job(t, workflow, jobName)
	// The condition is a block scalar, which workflowfile.JobIf refuses.
	if !strings.Contains(job, "    if: >-\n      github.event.workflow_run.conclusion == 'success' &&\n") {
		t.Errorf("%s, job %q no longer opens its condition on the Docker Image run's success", workflow, jobName)
	}
	if !strings.Contains(job, "\n      actions: read\n") {
		t.Errorf("%s, job %q cannot read the Docker Image run's jobs without `actions: read`", workflow, jobName)
	}
	names := stepNames(t, job)
	if len(names) < 2 || names[1] != step {
		t.Errorf("%s, job %q runs %v; %q must come right after the tag-name check, before anything is checked out or built", workflow, jobName, names, step)
	}
	if found := workflowfile.JobFailOpenKeys(job); len(found) > 0 {
		t.Errorf("%s, job %q carries %q", workflow, jobName, found)
	}
	for _, s := range workflowfile.Steps(job) {
		if found := workflowfile.StepFailOpenKeys(s); len(found) > 0 {
			t.Errorf("%s, job %q has a step carrying %q", workflow, jobName, found)
		}
	}
	script := stepScript(t, job, step)
	// The shim below answers in place of the filter, so the filter is held whole.
	if !strings.Contains(script, `--jq '.jobs[] | select(.name == "verify-mirror") | .conclusion')"; then`) || !strings.Contains(script, "jobs?filter=latest") {
		t.Errorf("%s, step %q no longer asks the run's latest attempt for the job named verify-mirror", workflow, step)
	}
	// The job the step names by its id; Job fails the test when it is gone.
	workflowfile.Job(t, publishWorkflow, operatorCheckJob)

	for _, testCase := range []struct {
		name        string
		answer      string
		ghFails     bool
		wantRefusal string
	}{
		{name: "verified", answer: "success"},
		{name: "failed", answer: "failure", wantRefusal: "concluded as 'failure'"},
		{name: "skipped", answer: "skipped", wantRefusal: "concluded as 'skipped'"},
		{name: "absent", answer: "", wantRefusal: "concluded as 'absent'"},
		{name: "named twice", answer: "success\nsuccess", wantRefusal: "not one success"},
		{name: "the run's jobs cannot be read", ghFails: true, wantRefusal: "could not be read"},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			shim := `gh() { printf 'GH %s\n' "$*" >&2; [ -z "${GH_FAIL:-}" ] || return 1; printf '%b' "$GH_ANSWER"; [ -z "$GH_ANSWER" ] || printf '\n'; }`
			command := runBashScript(t, bash, job, step, shim+"\n"+script)
			command.Env = append(os.Environ(),
				"GITHUB_REPOSITORY=ovumcy/ovumcy-web", "RUN_ID=42", "RELEASE_TAG=v2.1.0",
				"GH_ANSWER="+strings.ReplaceAll(testCase.answer, "\n", `\n`),
			)
			if testCase.ghFails {
				command.Env = append(command.Env, "GH_FAIL=1")
			}
			output, err := command.CombinedOutput()
			text := string(output)
			if !strings.Contains(text, "GH api --paginate repos/ovumcy/ovumcy-web/actions/runs/42/jobs?filter=latest") {
				t.Errorf("the step did not ask run 42's latest attempt for its jobs:\n%s", text)
			}
			if testCase.wantRefusal != "" {
				if err == nil {
					t.Fatalf("the step let binaries build over a mirror that is not verified:\n%s", text)
				}
				requireRefusalReason(t, text, testCase.wantRefusal)
				return
			}
			if err != nil {
				t.Fatalf("the step held binaries back over a verified mirror: %v\n%s", err, text)
			}
		})
	}
}

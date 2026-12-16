package publishorder

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/ovumcy/ovumcy-web/scripts/workflowfile"
)

const (
	operatorCheckJob  = "verify-mirror"
	operatorCheckStep = "Verify the Docker Hub mirror the way an operator does"
	driftWorkflow     = ".github/workflows/signature-drift.yml"
	driftJob          = "verify-aliases"
	driftStep         = "Verify latest and main on GHCR and on the Docker Hub mirror"
	listingAttempts   = 3
	rateLimitAttempts = 3
	signedSHA         = "0123456789abcdef0123456789abcdef01234567"
)

// TestTheOperatorsCheckRunsAfterEveryMirroredPublish holds the wiring of the
// `verify-mirror` job. The publish job reads the mirror's signature back by
// digest; only this job asks Docker Hub the way SECURITY.md tells an operator
// to, through the referrers listing. Wired to the wrong outputs it verifies
// nothing, and wired to run only on some publishes it leaves the rest
// verifiable on the workflow's word alone.
func TestTheOperatorsCheckRunsAfterEveryMirroredPublish(t *testing.T) {
	publish := workflowfile.Job(t, publishWorkflow, publishJob)
	for _, output := range []string{
		"digest: ${{ steps.build.outputs.digest }}",
		"mirrored: ${{ steps.mirror.outcome == 'success' }}",
	} {
		if !strings.Contains(publish, "\n      "+output+"\n") {
			t.Errorf("%s, job %q no longer exports %q, so %q is handed something other than the digest the mirror step signed and read back", publishWorkflow, publishJob, output, operatorCheckJob)
		}
	}

	// The runner drops a job output that carries a secret's value, and the
	// image path carries the registry username: handed on, it arrives empty.
	if strings.Contains(publish, "\n      image_path:") {
		t.Errorf("%s, job %q hands on the image path as an output; the runner drops it whenever a secret is a substring of it, so %q must derive the path itself", publishWorkflow, publishJob, operatorCheckJob)
	}

	job := workflowfile.Job(t, publishWorkflow, operatorCheckJob)
	needs, err := workflowfile.JobNeeds(job)
	if err != nil || !slices.Equal(needs, []string{publishJob}) {
		t.Errorf("%s, job %q needs %v (%v), want exactly [%s]: it reads the publish job's outputs and must run after it", publishWorkflow, operatorCheckJob, needs, err, publishJob)
	}
	condition, err := workflowfile.JobIf(job)
	if err != nil {
		t.Fatalf("%s, job %q: %v", publishWorkflow, operatorCheckJob, err)
	}
	// Without a status function the condition gets an implicit `success()`,
	// which `publish`'s always-skipped ancestor turns into a skip.
	if want := "${{ !cancelled() && needs.publish.result == 'success' && needs.publish.outputs.mirrored == 'true' }}"; condition != want {
		t.Errorf("%s, job %q runs on %q, want %q: every publish that mirrored is checked, and nothing else is", publishWorkflow, operatorCheckJob, condition, want)
	}
	if found := workflowfile.JobFailOpenKeys(job); len(found) > 0 {
		t.Errorf("%s, job %q carries %q: a mirror an operator cannot verify would leave the run green", publishWorkflow, operatorCheckJob, found)
	}
	for _, step := range workflowfile.Steps(job) {
		if found := workflowfile.StepFailOpenKeys(step); len(found) > 0 {
			t.Errorf("%s, job %q has a step carrying %q: a refused check would pass", publishWorkflow, operatorCheckJob, found)
		}
	}

	// The same cosign the publish job signs with: a different version is a
	// different reader, and the operator's answer is the one asked for.
	release := regexp.MustCompile(`cosign-release: (\S+)`)
	signer := release.FindStringSubmatch(stepBlock(t, publish, installCosignStep))
	checker := release.FindStringSubmatch(stepBlock(t, job, installCosignStep))
	if signer == nil || checker == nil || signer[1] != checker[1] {
		t.Errorf("%s: %q installs cosign %v and %q installs %v; the check must read with the version that signed", publishWorkflow, publishJob, signer, operatorCheckJob, checker)
	}
}

// TestTheOperatorsCheckIsTheDocumentedCommand reads the one `cosign verify`
// the job runs. It is the command SECURITY.md gives an operator, pinned to
// this run's own ref and commit — the publish job's repository-wide pattern
// would accept a signature any other run of this workflow issued.
func TestTheOperatorsCheckIsTheDocumentedCommand(t *testing.T) {
	job := workflowfile.Job(t, publishWorkflow, operatorCheckJob)
	block := stepBlock(t, job, operatorCheckStep)
	script := withoutComments(stepScript(t, job, operatorCheckStep))

	for _, env := range []string{
		"DIGEST: ${{ needs.publish.outputs.digest }}",
		"SIGNED_REF: ${{ github.ref }}",
		"SIGNED_SHA: ${{ github.sha }}",
	} {
		if !strings.Contains(block, "\n          "+env+"\n") {
			t.Errorf("step %q no longer sets %q", operatorCheckStep, env)
		}
	}
	if strings.Contains(script, "--certificate-identity-regexp") {
		t.Errorf("step %q verifies against a pattern, which accepts every run of this workflow; the operator's command pins the identity", operatorCheckStep)
	}
	for _, flag := range []string{
		`cosign verify "${mirror_ref}"`,
		`--certificate-identity "https://github.com/${GITHUB_REPOSITORY}/.github/workflows/docker-image.yml@${SIGNED_REF}"`,
		`--certificate-oidc-issuer https://token.actions.githubusercontent.com`,
		`--certificate-github-workflow-ref "${SIGNED_REF}"`,
		`--certificate-github-workflow-sha "${SIGNED_SHA}"`,
		`mirror_ref="docker.io/${IMAGE_PATH}@${DIGEST}"`,
		`IMAGE_PATH="${GITHUB_REPOSITORY,,}"`,
	} {
		if !strings.Contains(script, flag) {
			t.Errorf("step %q no longer runs %s, so what it verifies is not what SECURITY.md tells an operator to run", operatorCheckStep, flag)
		}
	}
	if regexp.MustCompile(`(?m)^\s*docker login|login-action`).MatchString(job) {
		t.Errorf("job %q logs in to a registry; an operator reads anonymously, so the check must too", operatorCheckJob)
	}
}

// operatorShims returns `curl`, `jq`, `python3`, `cosign` and `sleep` as
// shell functions. Docker Hub's referrers listing names no signature for the
// first LISTING_MISSES reads and one after; LISTING_STATUS replaces its 200,
// and LISTING_TRANSPORT makes every read fail before an answer. cosign answers
// with Docker Hub's rate limit for its first COSIGN_THROTTLES calls, then
// refuses with COSIGN_REFUSAL when that is set.
func operatorShims(t *testing.T) string {
	t.Helper()
	python := shellQuote(filepath.ToSlash(requirePython(t)))
	return strings.Join([]string{
		// The listing is read inside a command substitution, a subshell, so
		// the counts live in files rather than variables.
		`listing_count="$(mktemp)"; printf 0 > "$listing_count"`,
		`cosign_count="$(mktemp)"; printf 0 > "$cosign_count"`,
		`sleep() { printf 'SLEEP %s\n' "$*" >&2; }`,
		// The token read drains its pipe: left unread, the curl shim writing into
		// it can die of SIGPIPE, which `pipefail` reports as a failed fetch.
		`jq() { cat > /dev/null; printf 'bearer-token\n'; }`,
		`python3() { ` + python + ` "$@" | tr -d '\r'; }`,
		`curl() {`,
		`  local out="" previous="" argument`,
		`  for argument in "$@"; do [ "$previous" = -o ] && out="$argument"; previous="$argument"; done`,
		`  case "${@: -1}" in`,
		`    https://auth.docker.io/token*) printf '{"token":"t"}' ;;`,
		`    https://registry-1.docker.io/v2/*/referrers/*)`,
		`      printf 'LISTING %s\n' "${@: -1}" >&2`,
		`      if [ -n "${LISTING_TRANSPORT:-}" ]; then printf 'curl: (56) Recv failure: Connection reset by peer\n' >&2; return 56; fi`,
		`      printf '%s' "$(( $(cat "$listing_count") + 1 ))" > "$listing_count"`,
		`      if [ "$(cat "$listing_count")" -gt "${LISTING_MISSES:-0}" ]; then`,
		`        printf '{"manifests":[{"artifactType":"application/vnd.dev.sigstore.bundle.v0.3+json","digest":"sha256:aa"}]}' > "$out"`,
		`      else`,
		`        printf '{"manifests":[]}' > "$out"`,
		`      fi`,
		`      printf '%s' "${LISTING_STATUS:-200}" ;;`,
		`    *) printf 'unexpected curl %s\n' "$*" >&2; return 1 ;;`,
		`  esac`,
		`}`,
		`cosign() {`,
		`  printf 'COSIGN %s\n' "$*" >&2`,
		`  printf '%s' "$(( $(cat "$cosign_count") + 1 ))" > "$cosign_count"`,
		`  if [ "$(cat "$cosign_count")" -le "${COSIGN_THROTTLES:-0}" ]; then printf 'Error: GET https://index.docker.io/v2/: TOOMANYREQUESTS: You have reached your unauthenticated pull rate limit.\n' >&2; return 1; fi`,
		`  if [ -n "${COSIGN_REFUSAL:-}" ]; then printf '%s\n' "$COSIGN_REFUSAL" >&2; return 1; fi`,
		`}`,
	}, "\n")
}

// TestTheOperatorsCheckWaitsOnlyForTheListing runs the step with the registry
// and cosign shadowed. An empty listing is Docker Hub's indexer behind a
// signature the publish job already read back by digest, and is waited on; a
// listing Docker Hub refuses, and any cosign refusal, are answers.
func TestTheOperatorsCheckWaitsOnlyForTheListing(t *testing.T) {
	job := workflowfile.Job(t, publishWorkflow, operatorCheckJob)
	bash := requireBash(t)
	script := stepScript(t, job, operatorCheckStep)
	wantCosign := "COSIGN verify " + mirrorName + "@" + hubSubjectDigest +
		" --certificate-identity https://github.com/ovumcy/ovumcy-web/.github/workflows/docker-image.yml@refs/tags/v2.0.0" +
		" --certificate-oidc-issuer https://token.actions.githubusercontent.com" +
		" --certificate-github-workflow-ref refs/tags/v2.0.0 --certificate-github-workflow-sha " + signedSHA + "\n"

	for _, testCase := range []struct {
		name        string
		env         []string
		wantListing int
		wantCosign  int
		wantRefusal string
	}{
		{name: "listed at once", wantListing: 1, wantCosign: 1},
		{name: "listed late", env: []string{"LISTING_MISSES=" + strconv.Itoa(listingAttempts-1)}, wantListing: listingAttempts, wantCosign: 1},
		{name: "never listed", env: []string{"LISTING_MISSES=" + strconv.Itoa(listingAttempts)}, wantListing: listingAttempts, wantRefusal: "named no signature of"},
		{name: "the listing is refused", env: []string{"LISTING_STATUS=404"}, wantListing: 1, wantRefusal: "answered the referrers listing"},
		{name: "the listing is throttled throughout", env: []string{"LISTING_STATUS=429"}, wantListing: listingAttempts, wantRefusal: "named no signature of"},
		{name: "the listing fails on the server throughout", env: []string{"LISTING_STATUS=503"}, wantListing: listingAttempts, wantRefusal: "named no signature of"},
		{name: "the listing fails on transport throughout", env: []string{"LISTING_TRANSPORT=1"}, wantListing: listingAttempts, wantRefusal: "named no signature of"},
		{name: "cosign is throttled, then verifies", env: []string{"COSIGN_THROTTLES=" + strconv.Itoa(rateLimitAttempts-1)}, wantListing: 1, wantCosign: rateLimitAttempts},
		{name: "cosign is throttled throughout", env: []string{"COSIGN_THROTTLES=" + strconv.Itoa(rateLimitAttempts)}, wantListing: 1, wantCosign: rateLimitAttempts, wantRefusal: "refused by Docker Hub's rate limit on all"},
		{name: "cosign refuses after a throttle", env: []string{"COSIGN_THROTTLES=1", "COSIGN_REFUSAL=no matching signatures"}, wantListing: 1, wantCosign: 2, wantRefusal: "does not verify with the documented command"},
		{name: "a digest of the wrong shape", env: []string{"DIGEST=sha256:a/../x"}, wantRefusal: "which is not a digest"},
		{name: "cosign refuses", env: []string{"COSIGN_REFUSAL=no matching signatures"}, wantListing: 1, wantCosign: 1, wantRefusal: "no matching signatures"},
		{name: "the commit pin arrived empty", env: []string{"SIGNED_SHA="}, wantRefusal: "reached this step empty"},
		{name: "no digest arrived", env: []string{"DIGEST="}, wantRefusal: "nothing to verify on Docker Hub"},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			command := runBashScript(t, bash, job, operatorCheckStep, operatorShims(t)+"\n"+script)
			command.Env = append(os.Environ(),
				"DIGEST="+hubSubjectDigest,
				"SIGNED_REF=refs/tags/v2.0.0", "SIGNED_SHA="+signedSHA,
				"GITHUB_REPOSITORY=ovumcy/ovumcy-web",
				"LISTING_ATTEMPTS="+strconv.Itoa(listingAttempts), "LISTING_DELAY_SECONDS=1",
				"RATE_LIMIT_ATTEMPTS="+strconv.Itoa(rateLimitAttempts), "RATE_LIMIT_DELAY_SECONDS=1",
			)
			command.Env = append(command.Env, testCase.env...)
			output, err := command.CombinedOutput()
			text := string(output)

			if got := strings.Count(text, "LISTING "); got != testCase.wantListing {
				t.Errorf("the step read the listing %d time(s), want %d:\n%s", got, testCase.wantListing, text)
			}
			if got := strings.Count(text, "COSIGN verify "); got != testCase.wantCosign {
				t.Errorf("the step ran cosign verify %d time(s), want %d — once the listing names a signature, cosign's verdict is asked once:\n%s", got, testCase.wantCosign, text)
			}
			if testCase.wantCosign > 0 && !strings.Contains(text, wantCosign) {
				t.Errorf("the step ran cosign with other arguments than the documented command pinned to this run:\n%s", text)
			}
			if testCase.wantRefusal != "" {
				if err == nil {
					t.Fatalf("the step passed a mirror it should have refused:\n%s", text)
				}
				requireRefusalReason(t, text, testCase.wantRefusal)
				return
			}
			if err != nil {
				t.Fatalf("the step failed: %v\n%s", err, text)
			}
		})
	}
}

// TestTheShippedListingBudgetCoversTheMeasuredLag holds the shipped numbers:
// Docker Hub's listing has lagged past 280s behind a signature already
// pushed, so a budget that gives up sooner turns that lag into a red run.
func TestTheShippedListingBudgetCoversTheMeasuredLag(t *testing.T) {
	block := stepBlock(t, workflowfile.Job(t, publishWorkflow, operatorCheckJob), operatorCheckStep)
	read := func(key string) int {
		match := regexp.MustCompile(`\n {10}` + key + `: (\d+)\n`).FindStringSubmatch(block)
		if match == nil {
			t.Fatalf("step %q no longer sets %s as a literal", operatorCheckStep, key)
		}
		value, _ := strconv.Atoi(match[1])
		return value
	}
	attempts, delay := read("LISTING_ATTEMPTS"), read("LISTING_DELAY_SECONDS")
	if waited := (attempts - 1) * attempts / 2 * delay; waited < 600 {
		t.Errorf("step %q waits %ds in all for Docker Hub's listing; it has been seen to lag past 280s, so the budget must leave room well beyond that (at least 600s)", operatorCheckStep, waited)
	}
}

// TestTheDriftCheckAsksWhatAnOperatorAsks holds the nightly re-check: both
// moving aliases on both registries, each pinned to the ref form that signs
// it, the two registries required to agree, and nothing letting it pass.
func TestTheDriftCheckAsksWhatAnOperatorAsks(t *testing.T) {
	text := workflowfile.Read(t, driftWorkflow)
	if !regexp.MustCompile(`(?m)^  schedule:\n    - cron: "[^"]+"$`).MatchString(text) {
		t.Errorf("%s runs on no schedule, so drift after a publish is found only by an operator", driftWorkflow)
	}
	job := workflowfile.Job(t, driftWorkflow, driftJob)
	if found := workflowfile.JobFailOpenKeys(job); len(found) > 0 {
		t.Errorf("%s, job %q carries %q", driftWorkflow, driftJob, found)
	}
	for _, step := range workflowfile.Steps(job) {
		if found := workflowfile.StepFailOpenKeys(step); len(found) > 0 {
			t.Errorf("%s, job %q has a step carrying %q", driftWorkflow, driftJob, found)
		}
	}
	script := withoutComments(workflowfile.Step(t, driftWorkflow, driftJob, job, driftStep))
	for _, want := range []string{
		"for alias in latest main; do",
		"for registry in ghcr.io docker.io; do",
		`latest) identity="${signer}refs/tags/${highest//./\\.}\$" ;;`,
		`main) identity="${signer}refs/heads/main\$" ;;`,
		`signer="^https://github\.com/${GITHUB_REPOSITORY//./[.]}/\.github/workflows/docker-image\.yml@"`,
		"--certificate-oidc-issuer https://token.actions.githubusercontent.com",
		`"${digests[0]}" != "${digests[1]}"`,
		`exit "$failed"`,
	} {
		if !strings.Contains(script, want) {
			t.Errorf("%s, step %q no longer carries %s", driftWorkflow, driftStep, want)
		}
	}
}

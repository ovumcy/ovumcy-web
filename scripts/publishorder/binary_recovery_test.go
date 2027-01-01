package publishorder

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ovumcy/ovumcy-web/scripts/workflowfile"
)

const (
	binariesRefStep     = "Refuse a run that is not a release tag's"
	binariesImageStep   = "Refuse a release whose image is not verified"
	binariesReleaseStep = "Create or refill the draft release"
	recoveryTag         = "v2.1.0"
)

// TestEveryJobOfTheBinariesWaitsForTheVerifiedImage holds the order a tag push
// and a dispatch share: the image job judges the run's ref, then the image, and the build,
// the attestation and the release hang on it in one chain. A job or a step that
// can be skipped or passed over would let binaries out past that answer, and a
// condition on the image job would turn a wrong ref into a skipped run.
func TestEveryJobOfTheBinariesWaitsForTheVerifiedImage(t *testing.T) {
	image := workflowfile.Job(t, binariesWorkflow, "image")
	if names := strings.Join(stepNames(t, image), " | "); names != strings.Join([]string{binariesRefStep, installCosignStep, binariesImageStep}, " | ") {
		t.Errorf("%s, job image runs %q; the ref is judged first and the image last, with only the installer between", binariesWorkflow, names)
	}

	for job, want := range map[string]string{"image": "", "build": "image", "attest": "build", "release": "attest"} {
		block := workflowfile.Job(t, binariesWorkflow, job)
		if want != "" {
			needs, err := workflowfile.JobNeeds(block)
			if err != nil {
				t.Fatalf("%s, job %s: %v", binariesWorkflow, job, err)
			}
			if strings.Join(needs, ",") != want {
				t.Errorf("%s, job %s needs %v, want %s alone", binariesWorkflow, job, needs, want)
			}
		}
		if strings.Contains(block, "\n    if:") {
			t.Errorf("%s, job %s carries an `if:`: a condition of its own replaces the implicit success() of the chain, or skips the refusal", binariesWorkflow, job)
		}
		if found := workflowfile.JobFailOpenKeys(block); len(found) > 0 {
			t.Errorf("%s, job %s carries %q", binariesWorkflow, job, found)
		}
		for _, step := range workflowfile.Steps(block) {
			if found := workflowfile.StepFailOpenKeys(step); len(found) > 0 {
				t.Errorf("%s, job %s has a step carrying %q", binariesWorkflow, job, found)
			}
		}
	}

	publisher := stepBlock(t, workflowfile.Job(t, publishWorkflow, publishJob), installCosignStep)
	if got := stepBlock(t, image, installCosignStep); cosignPin(publisher) == "" || cosignPin(got) != cosignPin(publisher) {
		t.Errorf("%s installs cosign %q and %s signs with %q; the check must read with the version that signed", binariesWorkflow, cosignPin(got), publishWorkflow, cosignPin(publisher))
	}
}

// TestOneRunAtATimeWritesTheDraft holds the group on the job that writes the
// draft, and nowhere else: a tag run and a dispatch both reach that job, and a
// group named on two levels of one run could make the run wait for itself.
func TestOneRunAtATimeWritesTheDraft(t *testing.T) {
	const group = "\n    concurrency:\n      group: release-binaries-${{ github.ref }}\n      cancel-in-progress: false\n"
	if !strings.Contains(workflowfile.Job(t, binariesWorkflow, "release"), group) {
		t.Errorf("%s, job release does not hold the group of its tag", binariesWorkflow)
	}
	if found := strings.Count(workflowfile.Read(t, binariesWorkflow), "concurrency:"); found != 1 {
		t.Errorf("%s names %d concurrency groups, want the release job's alone", binariesWorkflow, found)
	}
	if strings.Contains(workflowfile.Job(t, publishWorkflow, "release-binaries"), "concurrency:") {
		t.Errorf("%s, job release-binaries names a concurrency group beside the called job's own", publishWorkflow)
	}
}

// TestTheBinariesRefuseARunThatIsNotAReleaseTags runs the first step. A
// dispatch can be started at any branch or tag by someone with write access,
// and only a release tag's ref puts that release into the certificate.
func TestTheBinariesRefuseARunThatIsNotAReleaseTags(t *testing.T) {
	bash := requireBash(t)
	job := workflowfile.Job(t, binariesWorkflow, "image")
	script := stepScript(t, job, binariesRefStep)

	for _, testCase := range []struct {
		name, refType, ref, sha, wantRefusal string
	}{
		{name: "a release tag", refType: "tag", ref: "v2.1.0", sha: signedSHA},
		{name: "a pre-release tag", refType: "tag", ref: "v2.1.0-rc.1", sha: signedSHA},
		{name: "main", refType: "branch", ref: "main", sha: signedSHA, wantRefusal: "not at a release tag"},
		{name: "a branch named like a release", refType: "branch", ref: "v2.1.0", sha: signedSHA, wantRefusal: "not at a release tag"},
		{name: "no ref type", ref: "v2.1.0", sha: signedSHA, wantRefusal: "not at a release tag"},
		{name: "another tag", refType: "tag", ref: "vendor-2", sha: signedSHA, wantRefusal: "is not a vX.Y.Z tag"},
		{name: "a tag with a second line", refType: "tag", ref: "v2.1.0\nx", sha: signedSHA, wantRefusal: "is not a vX.Y.Z tag"},
		{name: "no commit", refType: "tag", ref: "v2.1.0", wantRefusal: "is not a 40-hex SHA"},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			command := runBashScript(t, bash, job, binariesRefStep, script)
			command.Env = append(os.Environ(), "REF_TYPE="+testCase.refType, "RELEASE_TAG="+testCase.ref, "RUN_SHA="+testCase.sha)
			output, err := command.CombinedOutput()
			judgeRun(t, string(output), err, testCase.wantRefusal)
		})
	}
}

// imageShims answer for the registries and for GitHub on a dispatch. HUB names
// what Docker Hub does: `signed`, `missing`, `untagged` for a signed copy no tag
// names, `another` for a tag on another digest, `unsigned`, or `throttled` for
// its rate limit on every signature read.
const imageShims = `
docker() {
  printf 'DOCKER %s\n' "$*" >&2
  case "$4 $HUB" in
    "docker.io/"*" missing" | "docker.io/"*" untagged") printf 'ERROR: not found\n' >&2; return 1 ;;
    "docker.io/"*" another") printf 'sha256:%064d\n' 7 ;;
    *) [ -z "${GHCR_FAIL:-}" ] || return 1; printf '%s\n' "$GHCR_DIGEST" ;;
  esac
}
sleep() { printf 'SLEEP %s\n' "$*" >&2; }
gh() { printf 'GH %s\n' "$*" >&2; [ -z "${PROVENANCE_FAIL:-}" ]; }
cosign() {
  printf 'COSIGN %s\n' "$*" >&2
  case "$2" in
    ghcr.io/*) [ -z "${GHCR_UNSIGNED:-}" ] || { printf 'Error: no matching signatures\n' >&2; return 1; } ;;
    docker.io/*)
      case "$HUB" in
        signed | untagged | another) ;;
        unsigned) printf 'Error: no matching signatures\n' >&2; return 1 ;;
        missing) printf 'Error: MANIFEST_UNKNOWN: manifest unknown\n' >&2; return 1 ;;
        throttled) printf 'Error: TOOMANYREQUESTS: You have reached your pull rate limit.\n' >&2; return 1 ;;
      esac ;;
    *) printf 'Error: unexpected reference\n' >&2; return 1 ;;
  esac
}
`

// TestADispatchBuildsOnlyOverTheSignedAndMirroredImage runs the image check as
// a dispatch at the tag reaches it. There is no `verify-mirror` job in such a
// run, so the published image itself is the proof: signed by docker-image.yml
// at this tag and commit on GHCR, attested there, and signed on Docker Hub.
func TestADispatchBuildsOnlyOverTheSignedAndMirroredImage(t *testing.T) {
	bash := requireBash(t)
	job := workflowfile.Job(t, binariesWorkflow, "image")
	pins := " --certificate-identity https://github.com/ovumcy/ovumcy-web/.github/workflows/docker-image.yml@refs/tags/" + recoveryTag +
		" --certificate-oidc-issuer https://token.actions.githubusercontent.com" +
		" --certificate-github-workflow-ref refs/tags/" + recoveryTag + " --certificate-github-workflow-sha " + signedSHA
	inOrder := []string{
		"DOCKER buildx imagetools inspect ghcr.io/ovumcy/ovumcy-web:" + recoveryTag,
		"COSIGN verify ghcr.io/ovumcy/ovumcy-web@" + digest + pins,
		"GH attestation verify oci://ghcr.io/ovumcy/ovumcy-web@" + digest + " --repo ovumcy/ovumcy-web" +
			" --signer-workflow ovumcy/ovumcy-web/.github/workflows/docker-image.yml" +
			" --source-ref refs/tags/" + recoveryTag + " --source-digest " + signedSHA,
		"DOCKER buildx imagetools inspect docker.io/ovumcy/ovumcy-web:" + recoveryTag,
		"COSIGN verify docker.io/ovumcy/ovumcy-web@" + digest + pins,
	}

	for _, testCase := range []struct {
		name string
		env  []string
		// wantCalls is how many of inOrder the step makes before it ends.
		wantCalls   int
		wantRefusal string
	}{
		{name: "verified on both registries", wantCalls: 5},
		{name: "no image on GHCR", env: []string{"GHCR_FAIL=1"}, wantCalls: 1, wantRefusal: "could not be read"},
		{name: "GHCR names no digest", env: []string{"GHCR_DIGEST="}, wantCalls: 1, wantRefusal: "not a sha256 digest"},
		{name: "unsigned on GHCR", env: []string{"GHCR_UNSIGNED=1"}, wantCalls: 2, wantRefusal: "does not verify as signed by docker-image.yml"},
		{name: "no provenance for this tag", env: []string{"PROVENANCE_FAIL=1"}, wantCalls: 3, wantRefusal: "build provenance"},
		{name: "Docker Hub lacks it", env: []string{"HUB=missing"}, wantCalls: 4, wantRefusal: "gh workflow run promote-latest.yml --ref main -f tag=" + recoveryTag},
		{name: "Docker Hub has the signed copy and no tag", env: []string{"HUB=untagged"}, wantCalls: 4, wantRefusal: "gh workflow run promote-latest.yml --ref main -f tag=" + recoveryTag},
		{name: "Docker Hub's tag names another image", env: []string{"HUB=another"}, wantCalls: 4, wantRefusal: "until the difference is explained"},
		{name: "unsigned on Docker Hub", env: []string{"HUB=unsigned"}, wantCalls: 5, wantRefusal: "gh workflow run promote-latest.yml --ref main -f tag=" + recoveryTag},
		{name: "Docker Hub throttles throughout", env: []string{"HUB=throttled"}, wantCalls: 5, wantRefusal: "rate limit on all 4 attempts"},
		{name: "another trigger", env: []string{"RUN_EVENT=schedule"}, wantRefusal: "has no check of the release's image"},
		{name: "no trigger", env: []string{"RUN_EVENT="}, wantRefusal: "has no check of the release's image"},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			text, err := runImageCheck(t, bash, job, testCase.env...)
			if testCase.wantCalls > 0 {
				requireOrderedLines(t, text, inOrder[:testCase.wantCalls])
			}
			for _, call := range inOrder[testCase.wantCalls:] {
				if strings.Contains(text, call) {
					t.Errorf("the step went on to %q after its refusal:\n%s", call, text)
				}
			}
			judgeRun(t, text, err, testCase.wantRefusal)
		})
	}
}

func runImageCheck(t *testing.T, bash, job string, env ...string) (string, error) {
	t.Helper()
	command := runBashScript(t, bash, job, binariesImageStep, imageShims+stepScript(t, job, binariesImageStep))
	command.Env = append(os.Environ(),
		"GITHUB_REPOSITORY=ovumcy/ovumcy-web", "RUN_ID=42", "RUN_EVENT=workflow_dispatch",
		"RELEASE_TAG="+recoveryTag, "RUN_SHA="+signedSHA, "GHCR_DIGEST="+digest, "HUB=signed",
	)
	for key, value := range declaredEnv(t, job, binariesImageStep) {
		command.Env = append(command.Env, key+"="+value)
	}
	command.Env = append(command.Env, env...)
	output, err := command.CombinedOutput()
	return string(output), err
}

// releaseShim keeps one GitHub release in the file RELEASE_STATE, as the line
// the step's own query prints for it: draft, prerelease, whether SHA256SUMS is
// attached. An empty file is no release.
const releaseShim = `
gh() {
  printf 'GH %s\n' "$*" >&2
  local draft prerelease sums argument
  read -r draft prerelease sums < "$RELEASE_STATE" || true
  case "$1 $2" in
    "api --paginate") cat "$RELEASE_STATE"; return 0 ;;
    "release create")
      draft=true; sums=false
      for argument in "$@"; do case "$argument" in --prerelease=*) prerelease="${argument#*=}" ;; esac; done ;;
    "release upload")
      [ -z "${UPLOAD_FAIL:-}" ] || return 1
      if [ "${@: -1}" = SHA256SUMS ]; then sums=true; fi ;;
    "release delete-asset") sums=false ;;
    *) printf 'unexpected gh %s\n' "$*" >&2; return 1 ;;
  esac
  printf '%s %s %s\n' "$draft" "$prerelease" "$sums" > "$RELEASE_STATE"
}
`

// TestAStoppedReleaseGetsItsBinariesWithoutASecondTag walks one release through
// the failure this path exists for, over stand-ins for the registries and the
// release API. The tag run wrote the GHCR tag and then lost Docker Hub: its
// re-run is refused before any write, a dispatch is refused while the mirror
// lacks the image, and once promote-latest.yml has brought it the dispatch
// fills the draft. A dispatch cut off half way, and a second one, both end at
// one complete draft; a published release takes nothing.
func TestAStoppedReleaseGetsItsBinariesWithoutASecondTag(t *testing.T) {
	bash := requireBash(t)
	publish := workflowfile.Job(t, publishWorkflow, publishJob)
	image := workflowfile.Job(t, binariesWorkflow, "image")
	release := workflowfile.Job(t, binariesWorkflow, "release")

	written := promotionRegistry()
	written.prior = map[string]string{recoveryTag: otherManifest}
	text, writes, err := runStep(t, bash, publish, promoteStep, map[string]string{
		"DIGEST": digest, "TAG_REFS": "ghcr.io/ovumcy/ovumcy-web:" + recoveryTag,
		"IMAGE_NAME": "ghcr.io/ovumcy/ovumcy-web", "IMAGE_PATH": "ovumcy/ovumcy-web",
		"REGISTRY_USER": "someone", "REGISTRY_PASSWORD": "stub",
	}, written)
	judgeRun(t, text, err, "gh workflow run release-binaries.yml --ref <tag>")
	if len(writes) != 0 {
		t.Fatalf("the re-run wrote %v over the tag that exists:\n%s", writes, text)
	}

	text, err = runImageCheck(t, bash, image, "HUB=missing")
	judgeRun(t, text, err, "gh workflow run promote-latest.yml --ref main -f tag="+recoveryTag)
	text, err = runImageCheck(t, bash, image, "HUB=signed")
	judgeRun(t, text, err, "")

	state := filepath.Join(t.TempDir(), "release")
	if err := os.WriteFile(state, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	fill := func(env ...string) (string, error) {
		return runReleaseStep(t, bash, release, recoveryTag, state, env...)
	}

	text, err = fill("UPLOAD_FAIL=1")
	if err == nil {
		t.Fatalf("a failed upload of the checksums left the step green:\n%s", text)
	}
	requireReleaseState(t, state, "true false false")

	text, err = fill()
	judgeRun(t, text, err, "")
	requireReleaseState(t, state, "true false true")
	requireOrderedLines(t, text, []string{
		"GH release upload " + recoveryTag + " --repo ovumcy/ovumcy-web --clobber -- ovumcy_amd64.tar.gz ovumcy_arm64.tar.gz",
		"GH release upload " + recoveryTag + " --repo ovumcy/ovumcy-web --clobber SHA256SUMS",
	})
	if strings.Contains(text, "GH release create") {
		t.Errorf("the second dispatch created a second draft:\n%s", text)
	}

	text, err = fill()
	judgeRun(t, text, err, "")
	requireReleaseState(t, state, "true false true")
	requireOrderedLines(t, text, []string{
		"GH release delete-asset " + recoveryTag + " SHA256SUMS",
		"GH release upload " + recoveryTag + " --repo ovumcy/ovumcy-web --clobber -- ovumcy_amd64.tar.gz",
		"GH release upload " + recoveryTag + " --repo ovumcy/ovumcy-web --clobber SHA256SUMS",
	})

	if err := os.WriteFile(state, []byte("false false true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	text, err = fill()
	judgeRun(t, text, err, "is already published")
	requireReleaseState(t, state, "false false true")
	if strings.Contains(text, "GH release ") {
		t.Errorf("the step touched a published release:\n%s", text)
	}
}

// TestTheReleaseStepMarksAPreReleaseByItsTag holds the one field of the draft
// that the tag decides, on a new draft and against a draft that disagrees.
func TestTheReleaseStepMarksAPreReleaseByItsTag(t *testing.T) {
	bash := requireBash(t)
	release := workflowfile.Job(t, binariesWorkflow, "release")
	for _, testCase := range []struct{ name, tag, before, after, wantRefusal string }{
		{name: "a stable tag", tag: "v2.1.0", after: "true false true"},
		{name: "a pre-release tag", tag: "v2.1.0-rc.1", after: "true true true"},
		{name: "a draft that says otherwise", tag: "v2.1.0-rc.1", before: "true false false\n", after: "true false false", wantRefusal: "fix the draft's flag or delete it"},
		{name: "two releases of one tag", tag: "v2.1.0", before: "true false false\ntrue false true\n", after: "true false false\ntrue false true", wantRefusal: "more than one release"},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			state := filepath.Join(t.TempDir(), "release")
			if err := os.WriteFile(state, []byte(testCase.before), 0o600); err != nil {
				t.Fatal(err)
			}
			text, err := runReleaseStep(t, bash, release, testCase.tag, state)
			judgeRun(t, text, err, testCase.wantRefusal)
			requireReleaseState(t, state, testCase.after)
		})
	}
}

// runReleaseStep runs the release job's step over two made-up archives and
// their real checksums, with GitHub's release kept in the file state.
func runReleaseStep(t *testing.T, bash, job, tag, state string, env ...string) (string, error) {
	t.Helper()
	runner := t.TempDir()
	assets := filepath.Join(runner, "out", "assets")
	if err := os.MkdirAll(assets, 0o755); err != nil {
		t.Fatal(err)
	}
	sums := ""
	for _, name := range []string{"ovumcy_amd64.tar.gz", "ovumcy_arm64.tar.gz"} {
		if err := os.WriteFile(filepath.Join(assets, name), []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
		sums += sha256Hex(name) + "  " + name + "\n"
	}
	for path, body := range map[string]string{filepath.Join(assets, "SHA256SUMS"): sums, filepath.Join(runner, "out", "notes.md"): "notes\n"} {
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	command := runBashScript(t, bash, job, binariesReleaseStep, releaseShim+stepScript(t, job, binariesReleaseStep))
	command.Env = append(os.Environ(),
		"GITHUB_REPOSITORY=ovumcy/ovumcy-web", "RELEASE_TAG="+tag,
		"RUNNER_TEMP="+filepath.ToSlash(runner), "RELEASE_STATE="+filepath.ToSlash(state),
	)
	command.Env = append(command.Env, env...)
	output, err := command.CombinedOutput()
	return string(output), err
}

func requireReleaseState(t *testing.T, state, want string) {
	t.Helper()
	got, err := os.ReadFile(state)
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(got)) != want {
		t.Errorf("the release now reads %q (draft, prerelease, checksums attached), want %q", strings.TrimSpace(string(got)), want)
	}
}

// judgeRun holds a step to its one expected end: green when wantRefusal is
// empty, otherwise red for that reason.
func judgeRun(t *testing.T, text string, err error, wantRefusal string) {
	t.Helper()
	if wantRefusal == "" {
		if err != nil {
			t.Fatalf("the step failed: %v\n%s", err, text)
		}
		return
	}
	if err == nil {
		t.Fatalf("the step passed what it should have refused:\n%s", text)
	}
	requireRefusalReason(t, text, wantRefusal)
}

func cosignPin(step string) string {
	for _, line := range strings.Split(step, "\n") {
		if value, ok := strings.CutPrefix(strings.TrimSpace(line), "cosign-release: "); ok {
			return value
		}
	}
	return ""
}

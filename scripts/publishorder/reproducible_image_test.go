package publishorder

import (
	"regexp"
	"strings"
	"testing"

	"github.com/ovumcy/ovumcy-web/scripts/workflowfile"
)

const (
	epochStep = "Read the commit time the image is stamped with"

	reproducibleWorkflow = ".github/workflows/reproducible-image.yml"
)

// TestThePublishedImageIsStampedWithTheCommitTime holds the three places that
// together make one commit build to one per-platform image manifest: the
// build-arg BuildKit reads as the clock, the exporter option that clamps every
// layer file to it, and the `created` label metadata-action would otherwise
// fill with the event's time. Each is checked against the text of the step that
// carries it, comments stripped, so the sentence explaining the setting does
// not satisfy the guard.
func TestThePublishedImageIsStampedWithTheCommitTime(t *testing.T) {
	job := workflowfile.Job(t, publishWorkflow, publishJob)

	push := withoutComments(stepBlock(t, job, pushStep))
	if !strings.Contains(push, "SOURCE_DATE_EPOCH=${{ steps.epoch.outputs.epoch }}") {
		t.Errorf("%s, step %q: no SOURCE_DATE_EPOCH build-arg read from the commit time step, so every layer and the image config carry the build's wall clock", publishWorkflow, pushStep)
	}
	if !strings.Contains(push, "rewrite-timestamp=true") {
		t.Errorf("%s, step %q: the image output does not rewrite layer timestamps, so files made during the build (`mkdir`, `apk add`) keep their build-time mtimes under the epoch", publishWorkflow, pushStep)
	}

	meta := withoutComments(stepBlock(t, job, metadataStep))
	if !strings.Contains(meta, "org.opencontainers.image.created=${{ steps.epoch.outputs.created }}") {
		t.Errorf("%s, step %q: the `created` label is not pinned to the commit time, so it carries the event's time and the config digest differs on every build", publishWorkflow, metadataStep)
	}

	// An empty SOURCE_DATE_EPOCH is ignored by BuildKit without a word, so the
	// outputs the two steps above read must be the ones this step writes.
	epochBlock := withoutComments(stepBlock(t, job, epochStep))
	for _, want := range []string{
		"id: epoch\n",
		`echo "epoch=${epoch}" >> "$GITHUB_OUTPUT"`,
		`echo "created=${created}" >> "$GITHUB_OUTPUT"`,
	} {
		if !strings.Contains(epochBlock, want) {
			t.Errorf("%s, step %q: missing %q, so the build reads an empty clock and stays unreproducible", publishWorkflow, epochStep, want)
		}
	}

	steps := stepNames(t, job)
	epoch, meta2, push2 := indexOf(steps, epochStep), indexOf(steps, metadataStep), indexOf(steps, pushStep)
	if epoch < 0 || epoch > meta2 || meta2 > push2 {
		t.Errorf("%s: step %q must run before %q and %q, which read its outputs (got positions %d, %d, %d)", publishWorkflow, epochStep, metadataStep, pushStep, epoch, meta2, push2)
	}
}

// TestTheReproducibleImageCheckPublishesNothing keeps the pull-request proof
// what it claims to be: a build that is compared and thrown away. A registry
// login, a push, a package-write or OIDC permission would turn a check any
// contributor's change can trigger into a publisher.
func TestTheReproducibleImageCheckPublishesNothing(t *testing.T) {
	body := withoutComments(workflowfile.Read(t, reproducibleWorkflow))

	for _, forbidden := range []string{
		"pull_request_target",
		"workflow_run",
		"packages: write",
		"contents: write",
		"write-all",
		"id-token:",
		"docker/login-action",
		"build-push-action",
		"secrets.",
		"push=true",
		"--push",
	} {
		if strings.Contains(body, forbidden) {
			t.Errorf("%s contains %q: this check builds and compares, it never publishes", reproducibleWorkflow, forbidden)
		}
	}
	if !strings.Contains(body, "pull_request:") {
		t.Errorf("%s does not run on a pull request, so the reproducibility proof is not on the change that can break it", reproducibleWorkflow)
	}
	if !strings.Contains(body, "scripts/ci/reproducible-image.sh") {
		t.Errorf("%s does not run scripts/ci/reproducible-image.sh", reproducibleWorkflow)
	}
}

// TestTheRebuildAndThePublishUseOneBuildKit holds the pin in its two places:
// the publish job's builder and the rebuild script's. A different BuildKit can
// change the image bytes on its own, so the check would compare two builders
// rather than two builds; an unpinned tag would move under both.
func TestTheRebuildAndThePublishUseOneBuildKit(t *testing.T) {
	pin := regexp.MustCompile(`moby/buildkit:v[0-9]+\.[0-9]+\.[0-9]+@sha256:[0-9a-f]{64}`)

	job := workflowfile.Job(t, publishWorkflow, publishJob)
	buildx := withoutComments(stepBlock(t, job, "Set up Docker Buildx"))
	published := pin.FindString(buildx)
	if published == "" || !strings.Contains(buildx, "driver-opts: image="+published+"\n") {
		t.Fatalf("%s, step %q: no digest-pinned `driver-opts: image=moby/buildkit:vX.Y.Z@sha256:…`:\n%s", publishWorkflow, "Set up Docker Buildx", buildx)
	}

	body := workflowfile.Read(t, "scripts/ci/reproducible-image.sh")
	if !strings.Contains(body, `buildkit_image="`+published+`"`) {
		t.Errorf("scripts/ci/reproducible-image.sh does not pin %s, the publish job's BuildKit", published)
	}
	if !strings.Contains(body, `--driver-opt "image=${buildkit_image}"`) {
		t.Errorf("scripts/ci/reproducible-image.sh does not hand its pinned BuildKit to `docker buildx create`")
	}
}

func indexOf(list []string, want string) int {
	for i, v := range list {
		if v == want {
			return i
		}
	}
	return -1
}

package publishorder

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ovumcy/ovumcy-web/scripts/workflowfile"
)

// `latest` is the newest stable release, and docker-image.yml never writes it:
// a release tag's run publishes and signs `vX.Y.Z` alone, and `latest` moves
// only through promote-latest.yml, after that workflow re-verifies the release
// digest bound to the tag's ref and its commit. This file holds the contract on
// the publishing side: the metadata step cannot produce the alias, and both
// writes — the promotion on GHCR and the alias loop of the Docker Hub mirror —
// refuse a list that carries it, before anything is written.

// TestTheMetadataStepDoesNotAddLatestOnItsOwn holds the metadata step's half.
// The action's default flavor adds `latest` to every tag event by itself, so the
// step must say `latest=false`; no tag line may ask for the alias; and no step
// output may switch one on, which is the shape the removed decision step had.
func TestTheMetadataStepDoesNotAddLatestOnItsOwn(t *testing.T) {
	job := workflowfile.Job(t, publishWorkflow, publishJob)
	metaBlock := withoutComments(stepBlock(t, job, metadataStep))

	if !strings.Contains(metaBlock, "\n          flavor: latest=false\n") {
		t.Errorf("%s, step %q sets no `flavor: latest=false` under `with:`, so the action's default `latest=auto` adds the alias on every tag event", publishWorkflow, metadataStep)
	}
	for _, forbidden := range []string{"value=latest", "is_default_branch", "steps.latest."} {
		if strings.Contains(metaBlock, forbidden) {
			t.Errorf("%s, step %q mentions %q: a release tag's run publishes `vX.Y.Z` alone, and `latest` moves only through %s", publishWorkflow, metadataStep, forbidden, promoteWorkflow)
		}
	}
	if text := withoutComments(workflowfile.Read(t, publishWorkflow)); strings.Contains(text, "publish_latest") || strings.Contains(text, "latest_dropped") {
		t.Errorf("%s still carries a `latest` decision or re-check output (`publish_latest`/`latest_dropped`): this workflow never decides `latest`", publishWorkflow)
	}
}

// latestInEveryPosition is a release list with `latest` placed first, between
// and last: a refusal that only looked at one position would let the others
// through.
var latestInEveryPosition = map[string]string{
	"latest first":  imageName + ":latest\n" + imageName + ":v2.0.0\n" + imageName + ":sha-5049126",
	"latest middle": imageName + ":v2.0.0\n" + imageName + ":latest\n" + imageName + ":sha-5049126",
	"latest last":   imageName + ":v2.0.0\n" + imageName + ":sha-5049126\n" + imageName + ":latest",
}

// TestTheGhcrPromotionRefusesALatestInItsList runs the promotion with `latest` in
// the list it is handed. Nothing at all may be written — not the version tag
// either, since a red run retracts no tag — and the refusal names why. The
// positive control is the same list without the alias, which is written whole.
func TestTheGhcrPromotionRefusesALatestInItsList(t *testing.T) {
	job := workflowfile.Job(t, publishWorkflow, publishJob)
	bash := requireBash(t)

	run := func(t *testing.T, tags string) (string, []string, error) {
		t.Helper()
		outputs := filepath.ToSlash(filepath.Join(t.TempDir(), "github_output"))
		return runStep(t, bash, job, promoteStep, map[string]string{
			"DIGEST": digest, "TAG_REFS": tags, "IMAGE_NAME": imageName, "IMAGE_PATH": imagePath,
			"REGISTRY_USER": "github-actions", "REGISTRY_PASSWORD": "stub", "GITHUB_OUTPUT": outputs,
		}, promotionRegistry())
	}

	for name, tags := range latestInEveryPosition {
		t.Run(name, func(t *testing.T) {
			output, writes, err := run(t, tags)
			if err == nil {
				t.Fatalf("the promotion accepted a list carrying `latest`, which only %s writes.\n%s", promoteWorkflow, output)
			}
			requireRefusalReason(t, output, "which this workflow never writes")
			if len(writes) != 0 {
				t.Errorf("the promotion wrote %v before refusing, and a red run retracts no tag", writes)
			}
		})
	}

	t.Run("a release list without latest is written whole", func(t *testing.T) {
		output, writes, err := run(t, imageName+":v2.0.0\n"+imageName+":sha-5049126")
		if err != nil {
			t.Fatalf("the promotion failed: %v\n%s", err, output)
		}
		if want := []string{"v2.0.0", "sha-5049126"}; !slices.Equal(writes, want) {
			t.Errorf("wrote tags %v, want %v\n%s", writes, want, output)
		}
	})
}

// runMirrorStep runs the Docker Hub mirror step with oras and cosign accepting
// every call, and returns what it printed, what it exported and its exit error.
func runMirrorStep(t *testing.T, env map[string]string) (string, string, error) {
	t.Helper()

	job := workflowfile.Job(t, publishWorkflow, publishJob)
	bash := requireBash(t)
	preamble := `sleep() { :; }` + "\n" + dockerHubShims(t, hubOptions{})

	outputs := filepath.ToSlash(filepath.Join(t.TempDir(), "github_output"))
	command := runBashScript(t, bash, job, mirrorStep, preamble+"\n"+stepScript(t, job, mirrorStep))
	command.Env = append(os.Environ(),
		"DIGEST="+digest, "IMAGE_NAME="+imageName, "MIRROR_NAME="+mirrorName, "IDENTITY_REGEXP="+identityRegexp, "RUN_SHA="+mirrorRunSHA,
		"GITHUB_REPOSITORY=ovumcy/ovumcy-web", "GITHUB_OUTPUT="+outputs,
		"VERIFY_ATTEMPTS=1", "VERIFY_DELAY_SECONDS=0", "RATE_LIMIT_ATTEMPTS=1", "RATE_LIMIT_DELAY_SECONDS=0",
	)
	for key, value := range env {
		command.Env = append(command.Env, key+"="+value)
	}
	output, err := command.CombinedOutput()
	written, _ := os.ReadFile(outputs)
	return string(output), string(written), err
}

// TestTheMirrorRefusesALatestInItsList is the same refusal at the second
// registry, judged before a byte moves: no `cosign copy` of any kind — not the
// digest, not the version alias — may run from a list carrying `latest`.
func TestTheMirrorRefusesALatestInItsList(t *testing.T) {
	for name, tags := range latestInEveryPosition {
		t.Run(name, func(t *testing.T) {
			output, _, err := runMirrorStep(t, map[string]string{"TAG_REFS": tags})
			if err == nil {
				t.Fatalf("the mirror accepted a list carrying `latest`, which only %s writes.\n%s", promoteWorkflow, output)
			}
			requireRefusalReason(t, output, "which this workflow never writes")
			if strings.Contains(output, "COSIGN copy") {
				t.Errorf("the mirror copied before refusing, and a red run retracts nothing it wrote:\n%s", output)
			}
		})
	}

	for name, sha := range map[string]string{"an empty commit": "", "a short commit": "5049126"} {
		t.Run(name, func(t *testing.T) {
			output, _, err := runMirrorStep(t, map[string]string{"TAG_REFS": imageName + ":v2.0.0", "RUN_SHA": sha})
			if err == nil {
				t.Fatalf("the mirror accepted a commit it cannot bind its signature checks to.\n%s", output)
			}
			requireRefusalReason(t, output, "not a 40-hex SHA")
			if strings.Contains(output, "COSIGN") {
				t.Errorf("the mirror called cosign before refusing:\n%s", output)
			}
		})
	}

	t.Run("a release list without latest is mirrored", func(t *testing.T) {
		output, _, err := runMirrorStep(t, map[string]string{"TAG_REFS": imageName + ":v2.0.0"})
		if err != nil {
			t.Fatalf("the mirror failed: %v\n%s", err, output)
		}
		if want := "COSIGN copy --force " + imageName + "@" + digest + " " + mirrorName + ":v2.0.0\n"; !strings.Contains(output, want) {
			t.Errorf("the mirror did not copy the version tag (wanted %q):\n%s", want, output)
		}
	})
}

// TestTheChecksDemandEveryTagInTheList: the anonymous read-backs on both
// registries ask about every tag they are handed, `latest` included. The skip
// they once carried for a dropped `latest` is gone with the drop, so a stale
// `LATEST_DROPPED=true` in the environment must not wave an alias through.
func TestTheChecksDemandEveryTagInTheList(t *testing.T) {
	job := workflowfile.Job(t, publishWorkflow, publishJob)
	bash := requireBash(t)
	refs := imageName + ":v2.0.0\n" + imageName + ":latest"

	for _, step := range []string{publicStep, mirrorVerifyStep} {
		t.Run(step, func(t *testing.T) {
			reg := defaultRegistry()
			reg.resolves = map[string]string{"v2.0.0": canonicalManifest, "latest": otherManifest}
			output, _, err := runStep(t, bash, job, step, map[string]string{
				"DIGEST": digest, "TAG_REFS": refs, "IMAGE_NAME": imageName, "IMAGE_PATH": imagePath,
				"MIRROR_NAME": mirrorName, "LATEST_DROPPED": "true",
			}, reg)
			if err == nil {
				t.Fatalf("the check passed a tag that is not the signed digest.\n%s", output)
			}
			requireRefusalReason(t, output, "not to the signed digest")
		})
	}
}

package publishorder

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/ovumcy/ovumcy-web/scripts/workflowfile"
)

const (
	shapeOpen  = `fetched_layer="$(python3 -c '`
	shapeClose = `' "$fetched_manifest" "$DIGEST")"`
)

// TestTheMirrorJudgesTheServedManifestsShape runs the mirror step's own
// shape check over manifests that hash true and are not a cosign signature
// over the digest: another subject, another artifact or predicate type, a
// layer too many, a layer of another type, a layer digest of the wrong form.
// The served bytes are checked against the digest the step pushed, so only a
// step that built the wrong manifest can reach this branch — which is why it
// is driven here, directly, and once through the whole step below.
func TestTheMirrorJudgesTheServedManifestsShape(t *testing.T) {
	script := stepScript(t, workflowfile.Job(t, publishWorkflow, publishJob), mirrorStep)
	start := strings.Index(script, shapeOpen)
	end := strings.Index(script, shapeClose)
	if start < 0 || end < start {
		t.Fatalf("the mirror step no longer judges the served manifest with %s … %s", shapeOpen, shapeClose)
	}
	check := script[start+len(shapeOpen) : end]
	python := requirePython(t)
	layer := "sha256:" + strings.Repeat("e", 64)
	const bundle = "application/vnd.dev.sigstore.bundle.v0.3+json"

	valid := func() map[string]any {
		return map[string]any{
			"schemaVersion": 2,
			"mediaType":     "application/vnd.oci.image.manifest.v1+json",
			"artifactType":  bundle,
			"subject":       map[string]any{"digest": hubSubjectDigest},
			"annotations":   map[string]any{"dev.sigstore.bundle.predicateType": "https://sigstore.dev/cosign/sign/v1"},
			"layers":        []any{map[string]any{"mediaType": bundle, "digest": layer}},
		}
	}
	for _, testCase := range []struct {
		name   string
		mutate func(map[string]any)
		want   string
	}{
		{name: "a cosign signature over the digest", mutate: func(map[string]any) {}, want: layer},
		{name: "another subject", mutate: func(m map[string]any) { m["subject"] = map[string]any{"digest": digest} }},
		{name: "no subject", mutate: func(m map[string]any) { delete(m, "subject") }},
		{name: "another artifact type", mutate: func(m map[string]any) { m["artifactType"] = "application/vnd.dev.cosign.simplesigning.v1+json" }},
		{name: "another predicate type", mutate: func(m map[string]any) {
			m["annotations"] = map[string]any{"dev.sigstore.bundle.predicateType": "https://slsa.dev/provenance/v1"}
		}},
		{name: "two layers", mutate: func(m map[string]any) {
			m["layers"] = []any{map[string]any{"mediaType": bundle, "digest": layer}, map[string]any{"mediaType": bundle, "digest": layer}}
		}},
		{name: "no layer", mutate: func(m map[string]any) { m["layers"] = []any{} }},
		{name: "a layer of another type", mutate: func(m map[string]any) {
			m["layers"] = []any{map[string]any{"mediaType": "application/octet-stream", "digest": layer}}
		}},
		{name: "a layer digest that is a path", mutate: func(m map[string]any) {
			m["layers"] = []any{map[string]any{"mediaType": bundle, "digest": "sha256:../../x"}}
		}},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			manifest := valid()
			testCase.mutate(manifest)
			body, err := json.Marshal(manifest)
			if err != nil {
				t.Fatal(err)
			}
			file := filepath.Join(t.TempDir(), "manifest.json")
			if err := os.WriteFile(file, body, 0o600); err != nil {
				t.Fatal(err)
			}
			program := filepath.Join(t.TempDir(), "shape.py")
			if err := os.WriteFile(program, []byte(check), 0o600); err != nil {
				t.Fatal(err)
			}
			output, err := exec.Command(python, "-I", program, file, hubSubjectDigest).CombinedOutput()
			if err != nil {
				t.Fatalf("the shape check failed to run: %v\n%s", err, output)
			}
			if got := strings.TrimSpace(string(output)); got != testCase.want {
				t.Errorf("the shape check answered %q, want %q — an empty answer is the refusal", got, testCase.want)
			}
		})
	}
}

// TestTheMirrorRefusesAServedManifestOverAnotherSubject drives the refusal
// branch through the whole step: the check is asked about another subject
// than the one Docker Hub's manifest names, and the step must stop there,
// before any alias, with its own words.
func TestTheMirrorRefusesAServedManifestOverAnotherSubject(t *testing.T) {
	job := workflowfile.Job(t, publishWorkflow, publishJob)
	bash := requireBash(t)
	script := stepScript(t, job, mirrorStep)
	if strings.Count(script, shapeClose) != 1 {
		t.Fatalf("the mirror step no longer ends its shape check with %s", shapeClose)
	}
	other := "sha256:" + strings.Repeat("0", 64)
	script = strings.Replace(script, shapeClose, `' "$fetched_manifest" "`+other+`")"`, 1)

	preamble := `gh() { printf '%s\n' refs/tags/v2.0.0; }` + "\n" +
		`sleep() { :; }` + "\n" +
		highestTagExports + "\n" +
		dockerHubShims(t, hubOptions{})
	command := runBashScript(t, bash, job, mirrorStep, preamble+"\n"+script)
	command.Env = append(os.Environ(),
		"DIGEST="+hubSubjectDigest, "TAG_REFS="+imageName+":v2.0.0", "IMAGE_NAME="+imageName,
		"MIRROR_NAME="+mirrorName, "IDENTITY_REGEXP="+identityRegexp, "RUN_SHA="+mirrorRunSHA,
		"GITHUB_OUTPUT=/dev/null", "GITHUB_REPOSITORY=ovumcy/ovumcy-web", "REF_TYPE=tag", "REF_NAME=v2.0.0",
		"VERIFY_ATTEMPTS="+strconv.Itoa(verifyAttempts), "VERIFY_DELAY_SECONDS=0",
		"RATE_LIMIT_ATTEMPTS=1", "RATE_LIMIT_DELAY_SECONDS=0",
	)
	output, err := command.CombinedOutput()
	if err == nil {
		t.Fatalf("the step published a mirror whose served signature names another subject:\n%s", output)
	}
	requireRefusalReason(t, string(output), "is not a cosign signature over "+hubSubjectDigest)
	if strings.Contains(string(output), "ORAS blob fetch") {
		t.Errorf("the step fetched a bundle a manifest of the wrong shape named:\n%s", output)
	}
	requireNoMirrorTagBeforeTheSignature(t, string(output))
}

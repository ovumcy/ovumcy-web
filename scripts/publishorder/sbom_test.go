package publishorder

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/ovumcy/ovumcy-web/scripts/workflowfile"
)

// sbomDocument is the shape `imagetools inspect --format '{{ json .SBOM }}'`
// returns for one platform, cut down to the fields the step judges.
func sbomDocument(packages int) string {
	var entries []string
	for i := range packages {
		entries = append(entries, `{"name":"pkg`+strconv.Itoa(i)+`"}`)
	}
	return `{"SPDX":{"spdxVersion":"SPDX-2.3","packages":[` + strings.Join(entries, ",") + `]}}`
}

const (
	amd64Digest = "sha256:1111111111111111111111111111111111111111111111111111111111111111"
	arm64Digest = "sha256:2222222222222222222222222222222222222222222222222222222222222222"
)

// platformIndex is the index `imagetools inspect --raw` answers: one manifest
// per platform and the unknown/unknown attestation manifest BuildKit adds,
// which must never be taken for a platform.
func platformIndex(platforms ...string) string {
	digests := map[string]string{"linux/amd64": amd64Digest, "linux/arm64": arm64Digest}
	var entries []string
	for _, platform := range platforms {
		os, arch, _ := strings.Cut(platform, "/")
		entries = append(entries, `{"digest":"`+digests[platform]+`","platform":{"os":"`+os+`","architecture":"`+arch+`"}}`)
	}
	entries = append(entries, `{"digest":"sha256:3333333333333333333333333333333333333333333333333333333333333333","platform":{"os":"unknown","architecture":"unknown"}}`)
	return `{"manifests":[` + strings.Join(entries, ",") + `]}`
}

// sbomStubs shadows `docker` (SBOM answer, or the raw index when `--raw` is
// asked) and `cosign` (logs its argv, fails when told to). The order and
// content guards read names and substrings, and stay green over a check
// emptied to `|| true`; only running the script against an answer it must
// refuse can tell.
func sbomStubs(t *testing.T, sbomAnswer, indexAnswer string, failures int, cosignFailsOn string) (preamble, dockerLog, cosignLog string) {
	t.Helper()
	python := requirePython(t)
	stubDir := t.TempDir()
	for name, content := range map[string]string{"answer.json": sbomAnswer, "index.json": indexAnswer} {
		if err := os.WriteFile(filepath.Join(stubDir, name), []byte(content), 0o644); err != nil {
			t.Fatalf("write the stub %s: %v", name, err)
		}
	}
	dockerLog = filepath.ToSlash(filepath.Join(stubDir, "docker.log"))
	cosignLog = filepath.ToSlash(filepath.Join(stubDir, "cosign.log"))
	preamble = strings.Join([]string{
		`python3() { ` + shellQuote(filepath.ToSlash(python)) + ` "$@"; }`,
		`sleep() { :; }`,
		`docker() {`,
		`  printf '%s\n' "$*" >> ` + shellQuote(dockerLog),
		`  local calls; calls=$(wc -l < ` + shellQuote(dockerLog) + `)`,
		`  if [ "${calls}" -le ` + strconv.Itoa(failures) + ` ]; then echo "registry unavailable" >&2; return 1; fi`,
		`  case "$*" in *--raw*) cat ` + shellQuote(filepath.ToSlash(filepath.Join(stubDir, "index.json"))) + ` ;; *) cat ` + shellQuote(filepath.ToSlash(filepath.Join(stubDir, "answer.json"))) + ` ;; esac`,
		`}`,
		`cosign() {`,
		`  printf '%s\n' "$*" >> ` + shellQuote(cosignLog),
		`  case "$*" in *` + cosignFailsOn + `*) [ -n ` + shellQuote(cosignFailsOn) + ` ] && { echo "no matching attestations" >&2; return 1; } ;; esac`,
		`  return 0`,
		`}`,
	}, "\n")
	return preamble, dockerLog, cosignLog
}

func readLog(t *testing.T, path string) string {
	t.Helper()
	content, err := os.ReadFile(filepath.FromSlash(path))
	if err != nil {
		return ""
	}
	return string(content)
}

// TestTheSBOMStepRefusesADigestWithoutAnSPDXDocumentPerPlatform runs the SBOM
// read-back step against registry answers it must refuse.
func TestTheSBOMStepRefusesADigestWithoutAnSPDXDocumentPerPlatform(t *testing.T) {
	job := workflowfile.Job(t, publishWorkflow, publishJob)
	bash := requireBash(t)
	script := stepScript(t, job, sbomStep)

	both := `{"linux/amd64":` + sbomDocument(2) + `,"linux/arm64":` + sbomDocument(3) + `}`
	bothIndex := platformIndex("linux/amd64", "linux/arm64")

	for _, testCase := range []struct {
		name      string
		platforms string
		answer    string
		index     string
		// failures is how many reads fail before the registry answers.
		failures      int
		cosignFailsOn string
		wantRefusal   string
	}{
		{name: "every platform carries an SBOM", platforms: "linux/amd64,linux/arm64", answer: both, index: bothIndex},
		{
			name:        "one platform has no SBOM",
			platforms:   "linux/amd64,linux/arm64",
			answer:      `{"linux/amd64":` + sbomDocument(2) + `}`,
			index:       bothIndex,
			wantRefusal: "no SPDX SBOM with packages for linux/arm64",
		},
		{
			name:        "an SBOM listing no packages",
			platforms:   "linux/amd64,linux/arm64",
			answer:      `{"linux/amd64":` + sbomDocument(2) + `,"linux/arm64":` + sbomDocument(0) + `}`,
			index:       bothIndex,
			wantRefusal: "no SPDX SBOM with packages for linux/arm64",
		},
		{
			name:        "an index with no SBOM at all",
			platforms:   "linux/amd64,linux/arm64",
			answer:      `null`,
			index:       bothIndex,
			wantRefusal: "no SPDX SBOM with packages for linux/amd64",
		},
		{
			name:        "a document that is not SPDX",
			platforms:   "linux/amd64",
			answer:      `{"linux/amd64":{"SPDX":{"spdxVersion":"CycloneDX","packages":[{}]}}}`,
			index:       platformIndex("linux/amd64"),
			wantRefusal: "no SPDX SBOM with packages for linux/amd64",
		},
		{name: "a single-platform index answers the bare document", platforms: "linux/amd64", answer: sbomDocument(1), index: platformIndex("linux/amd64")},
		{
			// The bare form names no platform, so it cannot stand for two.
			name:        "the bare document where two platforms are expected",
			platforms:   "linux/amd64,linux/arm64",
			answer:      sbomDocument(1),
			index:       bothIndex,
			wantRefusal: "no SPDX SBOM with packages for linux/amd64",
		},
		{name: "a registry blip is asked again", platforms: "linux/amd64,linux/arm64", answer: both, index: bothIndex, failures: 2},
		{
			name:        "a registry that never answers",
			platforms:   "linux/amd64,linux/arm64",
			answer:      both,
			index:       bothIndex,
			failures:    3,
			wantRefusal: "failed 3 times",
		},
		{
			// The SBOM is in the index but this workflow signed no attestation
			// of it for the arm64 manifest.
			name:          "a platform whose SBOM attestation does not verify",
			platforms:     "linux/amd64,linux/arm64",
			answer:        both,
			index:         bothIndex,
			cosignFailsOn: arm64Digest,
			wantRefusal:   "(linux/arm64) carries no spdxjson attestation signed by this workflow",
		},
		{
			// A digest that only begins with `sha256:` is not one.
			name:        "a platform manifest whose digest is not 64 hex characters",
			platforms:   "linux/amd64",
			answer:      `{"linux/amd64":` + sbomDocument(1) + `}`,
			index:       strings.Replace(platformIndex("linux/amd64"), amd64Digest, "sha256:zz; rm -rf", 1),
			wantRefusal: "does not carry exactly one manifest for linux/amd64",
		},
		{
			name:        "a platform the index has no manifest for",
			platforms:   "linux/amd64,linux/arm64",
			answer:      both,
			index:       platformIndex("linux/amd64"),
			wantRefusal: "does not carry exactly one manifest for linux/arm64",
		},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			preamble, dockerLog, cosignLog := sbomStubs(t, testCase.answer, testCase.index, testCase.failures, testCase.cosignFailsOn)

			command := runBashScript(t, bash, job, sbomStep, preamble+"\n"+script)
			command.Env = append(os.Environ(),
				"IMAGE_NAME="+imageName,
				"IMAGE_DIGEST="+imageName+"@"+digest,
				"IDENTITY_REGEXP="+identityRegexp,
				"RUN_REF=refs/tags/v9.9.9",
				"RUN_SHA=0123456789abcdef0123456789abcdef01234567",
				"IMAGE_PLATFORMS="+testCase.platforms,
				"RUNNER_TEMP="+filepath.ToSlash(t.TempDir()),
			)
			output, err := command.CombinedOutput()

			calls := readLog(t, dockerLog)
			if calls == "" {
				t.Fatalf("the step never read the registry: %v\n%s", err, output)
			}
			for _, call := range strings.Split(strings.TrimSpace(calls), "\n") {
				if !strings.Contains(call, "buildx imagetools inspect "+imageName+"@"+digest+" ") {
					t.Errorf("the step read %q, not the pushed digest %s", call, digest)
				}
			}

			if testCase.wantRefusal != "" {
				if err == nil {
					t.Fatalf("the step accepted an answer it must refuse:\n%s", output)
				}
				if !strings.Contains(string(output), "::error::") || !strings.Contains(string(output), testCase.wantRefusal) {
					t.Errorf("the step refused without saying %q in an ::error:: line:\n%s", testCase.wantRefusal, output)
				}
				return
			}
			if err != nil {
				t.Fatalf("the step refused a digest carrying every SBOM: %v\n%s", err, output)
			}
			if !strings.Contains(string(output), "SBOM attestation verified on every platform") {
				t.Errorf("the step passed without reaching its verdict line:\n%s", output)
			}

			// Positive control: every expected platform's own manifest digest
			// was verified, under the identity the signature step derived and
			// the spdxjson predicate type, never under the index digest.
			verified := readLog(t, cosignLog)
			for _, platform := range strings.Split(testCase.platforms, ",") {
				want := map[string]string{"linux/amd64": amd64Digest, "linux/arm64": arm64Digest}[platform]
				line := ""
				for _, l := range strings.Split(verified, "\n") {
					if strings.Contains(l, imageName+"@"+want) {
						line = l
					}
				}
				for _, needle := range []string{"verify-attestation", "--type spdxjson", "--certificate-identity-regexp " + identityRegexp, "--certificate-github-workflow-ref refs/tags/v9.9.9", "--certificate-github-workflow-sha 0123456789abcdef0123456789abcdef01234567", "https://token.actions.githubusercontent.com"} {
					if !strings.Contains(line, needle) {
						t.Errorf("no verify-attestation call on %s for %s carrying %q:\n%s", want, platform, needle, verified)
					}
				}
			}
			if strings.Contains(verified, "@"+digest) {
				t.Errorf("an attestation was checked on the index digest, which carries none:\n%s", verified)
			}
		})
	}
}

// TestTheSBOMAttestStepBindsEachPlatformDocumentToItsOwnManifestDigest runs the
// step that CREATES the attestations with `cosign` shadowed, and holds what it
// signs: the platform's own SPDX document, as spdxjson, on that platform's
// manifest digest; nothing signed for an empty or missing document.
func TestTheSBOMAttestStepBindsEachPlatformDocumentToItsOwnManifestDigest(t *testing.T) {
	job := workflowfile.Job(t, publishWorkflow, publishJob)
	bash := requireBash(t)
	script := stepScript(t, job, sbomAttestStep)

	both := `{"linux/amd64":` + sbomDocument(2) + `,"linux/arm64":` + sbomDocument(3) + `}`
	bothIndex := platformIndex("linux/amd64", "linux/arm64")

	for _, testCase := range []struct {
		name        string
		answer      string
		index       string
		wantRefusal string
	}{
		{name: "both platforms are attested", answer: both, index: bothIndex},
		{
			name:        "an empty document is not attested",
			answer:      `{"linux/amd64":` + sbomDocument(2) + `,"linux/arm64":` + sbomDocument(0) + `}`,
			index:       bothIndex,
			wantRefusal: "no SPDX SBOM with packages for linux/arm64",
		},
		{
			name:        "a platform with no manifest is not attested",
			answer:      both,
			index:       platformIndex("linux/amd64"),
			wantRefusal: "does not carry exactly one manifest for linux/arm64",
		},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			preamble, _, cosignLog := sbomStubs(t, testCase.answer, testCase.index, 0, "")
			runnerTemp := filepath.ToSlash(t.TempDir())

			command := runBashScript(t, bash, job, sbomAttestStep, preamble+"\n"+script)
			command.Env = append(os.Environ(),
				"IMAGE_NAME="+imageName,
				"IMAGE_DIGEST="+imageName+"@"+digest,
				"IMAGE_PLATFORMS=linux/amd64,linux/arm64",
				"RUNNER_TEMP="+runnerTemp,
				"IDENTITY_REGEXP="+identityRegexp,
				"RUN_REF=refs/tags/v9.9.9",
				"RUN_SHA=0123456789abcdef0123456789abcdef01234567",
			)
			output, err := command.CombinedOutput()
			attested := readLog(t, cosignLog)

			if testCase.wantRefusal != "" {
				if err == nil {
					t.Fatalf("the step accepted what it must refuse:\n%s", output)
				}
				if !strings.Contains(string(output), "::error::") || !strings.Contains(string(output), testCase.wantRefusal) {
					t.Errorf("the step refused without saying %q in an ::error:: line:\n%s", testCase.wantRefusal, output)
				}
				if strings.Contains(attested, "linux-arm64") || strings.Contains(attested, arm64Digest) {
					t.Errorf("a platform that must be refused was attested anyway:\n%s", attested)
				}
				return
			}
			if err != nil {
				t.Fatalf("the step failed: %v\n%s", err, output)
			}
			for platform, want := range map[string]string{"amd64": amd64Digest, "arm64": arm64Digest} {
				found := false
				for _, line := range strings.Split(attested, "\n") {
					if strings.HasPrefix(line, "attest ") && strings.Contains(line, "--type spdxjson") &&
						strings.Contains(line, "sbom-linux-"+platform+".spdx.json") &&
						strings.HasSuffix(line, imageName+"@"+want) {
						found = true
					}
				}
				if !found {
					t.Errorf("no `cosign attest --type spdxjson` of the %s document on %s@%s:\n%s", platform, imageName, want, attested)
				}
			}
			if strings.Contains(attested, "@"+digest) {
				t.Errorf("an SBOM was attested on the index digest, not a platform manifest:\n%s", attested)
			}
			if strings.Contains(attested, "--key") {
				t.Errorf("the attestation is not keyless:\n%s", attested)
			}
		})
	}
}

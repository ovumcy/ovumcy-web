package publishorder

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/ovumcy/ovumcy-web/scripts/workflowfile"
)

// Real Docker Hub bytes, captured from docker.io/ovumcy/ovumcy-web after main
// run 49381932083 gave up on its referrers listing. hubBundleFixture is the
// Sigstore bundle that run's `cosign sign` pushed as the only layer of the
// referrer hubReferrerDigest, whose subject is hubSubjectDigest and whose
// `org.opencontainers.image.created` is hubSignedAt. The mirror step rebuilds
// that referrer from the bundle, the subject's descriptor and the signing
// second, and the fixtures below answer only hubReferrerDigest — so a step
// that rebuilds it one byte differently finds nothing and is refused here,
// exactly as Docker Hub would refuse it.
const (
	hubSubjectDigest  = "sha256:712efff38ae32ac55e9b13e71ac26f1e0d10bfe66ae7d86d4d2ceac7186cb5d5"
	hubSubjectType    = "application/vnd.oci.image.index.v1+json"
	hubSubjectSize    = "1611"
	hubReferrerDigest = "sha256:b5dbee0feb43955b2f5443f31bd1436b09accfcf64f7bccc78564f83b8f04c81"
	hubSignedAt       = 1797280977 // 2026-12-14T20:42:57Z
	hubBundleFixture  = "testdata/dockerhub-sign-bundle.json"
)

// hubOptions shapes the stand-in for Docker Hub and cosign that the mirror
// step's read-back runs against.
type hubOptions struct {
	// bundle is the file `cosign sign --bundle` writes; empty is the real one.
	bundle string
	// signedAt is what `date -u +%s` answers; zero is the real signing second.
	signedAt int64
	// referrerMisses is how many reads of the signature manifest answer
	// `not found` before Docker Hub holds it.
	referrerMisses int
	// readError, when set, is what every read of the signature manifest
	// prints instead of an answer: a refusal that is not an absence.
	readError string
	// verifyRefusal, when set, is what `cosign verify-blob-attestation`
	// prints when it refuses the bundle.
	verifyRefusal string
	// anyReferrer answers every signature-manifest read, for fixtures whose
	// subject is not the real one and whose subject is not the read-back.
	anyReferrer bool
}

// dockerHubShims returns `cosign`, `oras` and `date` as shell functions. The
// subject read answers the descriptor of whatever `$DIGEST` the step was
// handed; every other by-digest read answers `not found` in oras's words,
// except the real referrer (or, with anyReferrer, every digest).
func dockerHubShims(options hubOptions) string {
	bundle := options.bundle
	if bundle == "" {
		absolute, err := filepath.Abs(hubBundleFixture)
		if err != nil {
			panic(err)
		}
		bundle = filepath.ToSlash(absolute)
	}
	signedAt := options.signedAt
	if signedAt == 0 {
		signedAt = hubSignedAt
	}
	referrer := shellQuote(hubReferrerDigest)
	if options.anyReferrer {
		referrer = `*`
	}

	return strings.Join([]string{
		`hub_reads=0`,
		`date() { if [ "$*" = "-u +%s" ]; then printf '%s\n' ` + strconv.FormatInt(signedAt, 10) + `; else command date "$@"; fi; }`,
		`cosign() {`,
		`  printf 'COSIGN %s\n' "$*" >&2`,
		`  local previous="" argument`,
		`  case "$1" in`,
		`    sign) for argument in "$@"; do [ "$previous" = --bundle ] && cp ` + shellQuote(bundle) + ` "$argument"; previous="$argument"; done ;;`,
		`    verify-blob-attestation) if [ -n ` + shellQuote(options.verifyRefusal) + ` ]; then printf '%s\n' ` + shellQuote(options.verifyRefusal) + ` >&2; return 1; fi ;;`,
		`  esac`,
		`}`,
		`oras() {`,
		`  printf 'ORAS %s\n' "$*" >&2`,
		`  [ "$1 $2 $3" = "manifest fetch --descriptor" ] || return 0`,
		`  local ref="$4" wanted="${4##*@}"`,
		`  if [ "$wanted" = "$DIGEST" ]; then`,
		`    printf '{"mediaType":"%s","digest":"%s","size":%s}\n' ` + shellQuote(hubSubjectType) + ` "$wanted" ` + hubSubjectSize,
		`    return 0`,
		`  fi`,
		`  if [ -n ` + shellQuote(options.readError) + ` ]; then printf '%s\n' ` + shellQuote(options.readError) + ` >&2; return 1; fi`,
		`  case "$wanted" in`,
		`    ` + referrer + `)`,
		`      hub_reads=$(( hub_reads + 1 ))`,
		`      if [ "$hub_reads" -gt ` + strconv.Itoa(options.referrerMisses) + ` ]; then`,
		`        printf '{"mediaType":"application/vnd.oci.image.manifest.v1+json","digest":"%s","size":877}\n' "$wanted"`,
		`        return 0`,
		`      fi ;;`,
		`  esac`,
		`  printf 'Error response from registry: failed to find "%s": %s: not found\n' "$ref" "$ref" >&2`,
		`  return 1`,
		`}`,
	}, "\n")
}

// signedLines is the read-back as the step must run it on digest under
// identity, in order: the signing call keeping its bundle, the bundle verified
// against the signer, and the signature manifest read by its own digest. The
// bundle's path is mktemp's, so the lines are matched around it.
func signedLines(digest, identity string) []string {
	return []string{
		"COSIGN sign --yes --bundle ",
		" " + mirrorName + "@" + digest + "\n",
		"COSIGN verify-blob-attestation --new-bundle-format --bundle ",
		" --type https://sigstore.dev/cosign/sign/v1 --digest " + strings.TrimPrefix(digest, "sha256:") +
			" --digestAlg sha256 --certificate-identity-regexp " + identity +
			" --certificate-oidc-issuer https://token.actions.githubusercontent.com\n",
		"ORAS manifest fetch --descriptor " + mirrorName + "@" + digest + "\n",
	}
}

// referrerRead is the read that settles whether Docker Hub holds the signature.
const referrerRead = "ORAS manifest fetch --descriptor " + mirrorName + "@" + hubReferrerDigest + "\n"

// alteredBundle writes the real bundle with one byte more: a signature this
// fixture's verifier still accepts, and one Docker Hub does not hold.
func alteredBundle(dir string) string {
	body, err := os.ReadFile(hubBundleFixture)
	if err != nil {
		panic(err)
	}
	path := filepath.Join(dir, "altered-bundle.json")
	if err := os.WriteFile(path, append(body, ' '), 0o600); err != nil {
		panic(err)
	}
	return filepath.ToSlash(path)
}

// TestTheMirrorCopiesTheSignedDigestUnderOnlyItsOwnTags runs the copy step
// with `cosign` and `oras` shadowed. The order rule reads step names, and a
// name is all it reads: a mirror step that resolved `<image>:latest` and
// pushed whatever came back would keep its place in the sequence and put
// unsigned bytes under a public tag on the other registry.
func TestTheMirrorCopiesTheSignedDigestUnderOnlyItsOwnTags(t *testing.T) {
	job := workflowfile.Job(t, publishWorkflow, publishJob)
	bash := requireBash(t)
	script := stepScript(t, job, mirrorStep)

	// The real subject: the read-back rebuilds the signature manifest over
	// it, and the stand-in for Docker Hub answers only the real one.
	digest := hubSubjectDigest

	// `cosign`, `oras` and `date` are shadowed rather than stubbed per
	// endpoint: what this step owes is WHICH invocations it makes and IN WHICH
	// ORDER, and the arguments are the whole of that. dockerHubShims says
	// what each answers.
	preamble := func(options hubOptions) string {
		return `gh() { printf 'GH %s\n' "$*" >&2; if [ -n "${GH_FAIL:-}" ]; then return 1; fi; printf '%s\n' "${GH_REFS-refs/tags/v2.0.0}"; }` + "\n" +
			`sleep() { :; }` + "\n" +
			highestTagExports + "\n" +
			dockerHubShims(options)
	}

	aliases := func(tags ...string) []string {
		var lines []string
		for _, tag := range tags {
			lines = append(lines, "COSIGN copy --force "+imageName+"@"+digest+" "+mirrorName+":"+tag)
		}
		return lines
	}
	readBack := func(referrerReads int, tags ...string) []string {
		lines := append([]string{"ORAS copy " + imageName + "@" + digest + " " + mirrorName}, signedLines(digest, identityRegexp)...)
		for range referrerReads {
			lines = append(lines, referrerRead)
		}
		return append(lines, aliases(tags...)...)
	}

	for _, testCase := range []struct {
		name    string
		tagRefs string
		// identity is what the step is handed as the signer pattern. The
		// zero value is the fixture's pattern; emptyIdentity asks for the
		// value a workflow expression resolves to when the step that builds
		// it did not run.
		emptyIdentity bool
		// hub is how Docker Hub and cosign answer; refusedAfterSigning says
		// the case is refused past the copy and the signing call, rather
		// than over an input judged before either.
		hub                 hubOptions
		refusedAfterSigning bool
		// bundleOneByteOff signs with a bundle Docker Hub does not hold.
		bundleOneByteOff bool
		// wantVerifyCalls, when set, is exactly how many times the bundle
		// may be verified: a refusal that is an ANSWER is asked once.
		wantVerifyCalls int
		// wantCosign is the ORDERED sequence of invocations. Order is the
		// property, not a detail of it: an alias written before the signature
		// is read back is a public tag on a registry nobody can verify for as
		// long as the signing call keeps failing, which is the defect this
		// package exists to refuse — on the mirror it would be the same defect.
		wantCosign  []string
		wantRefusal string
	}{
		{
			// The bytes cross once, by `oras copy` to the bare repository, so
			// Docker Hub holds the manifest under no tag at all — not even the
			// `sha256-<hex>` one a `cosign copy` writes for each entity; the
			// mirror is signed and its signature read back there by digest;
			// only then is an alias written, and each from GHCR's digest.
			name:       "the tags this run derived",
			tagRefs:    imageName + ":v2.0.0\n" + imageName + ":latest",
			wantCosign: readBack(1, "v2.0.0", "latest"),
		},
		{
			// An empty pattern is not a loose check, it is no check: cosign
			// matches every certificate identity against it. Refused before
			// cosign is reached, so a mirror signed by another workflow
			// cannot be accepted while this reads green.
			name:          "the signer identity pattern arrived empty",
			tagRefs:       imageName + ":v2.0.0",
			emptyIdentity: true,
			wantRefusal:   "identity pattern reached this step empty",
		},
		{
			// A by-digest read that misses is a registry blip the small
			// budget absorbs; the aliases appearing after the LAST read is
			// what says the step waited rather than publishing on a verdict
			// it never got.
			name:       "the signature manifest answers late",
			tagRefs:    imageName + ":v2.0.0",
			hub:        hubOptions{referrerMisses: verifyAttempts - 1},
			wantCosign: readBack(verifyAttempts, "v2.0.0"),
		},
		{
			// The signing call reported success and Docker Hub holds nothing
			// under the digest its bundle and window allow. The manifest is on
			// Docker Hub by then — under no alias, which is what makes this a
			// red run rather than a published mirror nobody can verify.
			name:                "the signature manifest never appears",
			tagRefs:             imageName + ":v2.0.0\n" + imageName + ":latest",
			hub:                 hubOptions{referrerMisses: verifyAttempts},
			refusedAfterSigning: true,
			wantRefusal:         "carries no signature this repository issued",
		},
		{
			// The read is tied to the bytes this run signed: a bundle one
			// byte off rebuilds to a manifest Docker Hub does not hold, so it
			// is refused although the verifier accepted it.
			name:                "a bundle Docker Hub does not hold",
			tagRefs:             imageName + ":v2.0.0",
			bundleOneByteOff:    true,
			refusedAfterSigning: true,
			wantRefusal:         "carries no signature this repository issued",
		},
		{
			// And to the second cosign stamped: a window that misses it finds
			// nothing, rather than accepting a manifest it did not rebuild.
			name:                "a signing window that misses the stamped second",
			tagRefs:             imageName + ":v2.0.0",
			hub:                 hubOptions{signedAt: hubSignedAt + 1},
			refusedAfterSigning: true,
			wantRefusal:         "carries no signature this repository issued",
		},
		{
			// A read refused for another reason is an answer, not an absence.
			name:                "the signature manifest read fails on transport",
			tagRefs:             imageName + ":v2.0.0",
			hub:                 hubOptions{readError: "Error: Get \"https://registry-1.docker.io/v2/\": dial tcp: i/o timeout"},
			refusedAfterSigning: true,
			wantRefusal:         "not because Docker Hub lacks it",
		},
		{
			// A refusal that is an ANSWER. cosign found the bundle and would
			// not accept it, which no budget can change. Asked once, refused
			// on its own terms, and Docker Hub is never asked for it.
			name:                "the mirror is signed by an identity this repository did not issue",
			tagRefs:             imageName + ":v2.0.0",
			hub:                 hubOptions{verifyRefusal: "none of the signatures were verified against the certificate identity"},
			refusedAfterSigning: true,
			wantVerifyCalls:     1,
			wantRefusal:         "did not verify against this repository's signer identity",
		},
		{
			// The same list the promotion and the public check refuse, refused
			// here for the same reason and before the first copy: a foreign
			// reference found halfway would leave the mirror holding the tags
			// written ahead of it.
			name:        "a reference from another repository",
			tagRefs:     imageName + ":v2.0.0\ndocker.io/someone/else:latest",
			wantRefusal: "not a tag of",
		},
		{
			// An empty list is not a mirror of nothing, it is a run that would
			// report a mirror published having copied nothing at all.
			name:        "no tag at all",
			tagRefs:     "\n   \n",
			wantRefusal: "no tag to mirror",
		},
		{
			// Same fixture the promotion step guards against: a reference
			// with nothing after the colon matches the "is this image"
			// prefix check above and, absent this guard, would queue a
			// blank tag — landing a dangling `${MIRROR_NAME}:` copy
			// destination instead of failing loud.
			name:        "the metadata step derived no tag at all",
			tagRefs:     imageName + ":",
			wantRefusal: "names this image and no tag",
		},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			identity := identityRegexp
			if testCase.emptyIdentity {
				identity = ""
			}
			hub := testCase.hub
			if testCase.bundleOneByteOff {
				hub.bundle = alteredBundle(t.TempDir())
			}

			command := runBashScript(t, bash, job, mirrorStep, preamble(hub)+"\n"+script)
			command.Env = append(os.Environ(),
				"DIGEST="+digest,
				"TAG_REFS="+testCase.tagRefs,
				"IMAGE_NAME="+imageName,
				"MIRROR_NAME="+mirrorName,
				"IDENTITY_REGEXP="+identity,
				// The run's own tag is the only one there is, so `latest` stays
				// in the list; the cases that change that are in latest_test.go.
				"GITHUB_OUTPUT=/dev/null",
				"GITHUB_REPOSITORY=ovumcy/ovumcy-web",
				"REF_TYPE=tag",
				"REF_NAME=v2.0.0",
				// The attempt budget is the fixture's, not the workflow's. The
				// DELAY is what a test cannot afford, and driving it to zero is
				// why these are plain constants in the step's `env:` rather
				// than an expression nothing local can override. What the
				// SHIPPED numbers must be is
				// `TestTheShippedReadBackBudgetActuallyWaits`'s subject.
				"VERIFY_ATTEMPTS="+strconv.Itoa(verifyAttempts),
				"VERIFY_DELAY_SECONDS=0",
				"RATE_LIMIT_ATTEMPTS=1",
				"RATE_LIMIT_DELAY_SECONDS=0",
			)
			output, err := command.CombinedOutput()

			if testCase.wantVerifyCalls > 0 {
				if got := strings.Count(string(output), "COSIGN verify-blob-attestation "); got != testCase.wantVerifyCalls {
					t.Errorf("the step verified the bundle %d time(s), want %d — a refusal that is an answer must not be asked again:\n%s",
						got, testCase.wantVerifyCalls, output)
				}
				if strings.Contains(string(output), referrerRead) {
					t.Errorf("the step asked Docker Hub for a signature its verifier had already refused:\n%s", output)
				}
			}

			if testCase.wantRefusal != "" {
				if err == nil {
					t.Fatalf("the step mirrored a tag list it should have refused.\n%s", output)
				}
				requireRefusalReason(t, string(output), testCase.wantRefusal)

				// Every refusal but these is over an INPUT — the tag list, the
				// identity pattern — and the step judges all of them before it
				// reaches a registry, so nothing at all may have been run. The
				// weaker "no alias was written" would pass a step that moved
				// the cross-registry copy above the list it has not judged yet.
				if !testCase.refusedAfterSigning {
					if strings.Contains(string(output), "COSIGN") || strings.Contains(string(output), "ORAS") {
						t.Errorf("the step reached a registry before it had judged its own inputs:\n%s", output)
					}
					return
				}

				// The refusals that happen after the copy and the signing
				// call: those write nothing an operator can name, and a `:tag`
				// destination is the thing a red run cannot retract.
				// Judged on the destination alone: a check that also named
				// the source would go vacuous the day the source moves.
				if slices.ContainsFunc(strings.Split(string(output), "\n"), func(line string) bool {
					fields := strings.Fields(line)
					return len(fields) > 2 && (fields[0] == "COSIGN" || fields[0] == "ORAS") && fields[1] == "copy" && strings.HasPrefix(fields[len(fields)-1], mirrorName+":")
				}) {
					t.Errorf("the step wrote a mirrored alias on a run it refused, and a red run retracts no tag:\n%s", output)
				}
				requireNoMirrorTagBeforeTheSignature(t, string(output))
				return
			}
			if err != nil {
				t.Fatalf("the step failed on %q: %v\n%s", testCase.tagRefs, err, output)
			}
			requireOrderedLines(t, string(output), testCase.wantCosign)
			requireNoMirrorTagBeforeTheSignature(t, string(output))
		})
	}
}

// requireNoMirrorTagBeforeTheSignature holds the mirror to writing NO tag of
// any name on Docker Hub until its signature has been read back — the line
// the step prints once Docker Hub holds it. The ordered lines above are a
// subsequence check, so an extra copy slipped in ahead of them would still
// match; this reads every invocation before that line and allows exactly one
// copy there — `oras copy` to the bare repository, which pushes by digest and
// tags nothing. A `cosign copy`, even to a digest destination, also writes
// `sha256-<hex>` for each entity it copies: a public alias of the image on a
// registry where nothing is signed yet, which is the very defect the order
// exists to refuse.
func requireNoMirrorTagBeforeTheSignature(t *testing.T, output string) {
	t.Helper()

	for _, line := range strings.Split(output, "\n") {
		if strings.Contains(line, "Docker Hub holds it as") {
			return
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		if fields[1] != "copy" || (fields[0] != "COSIGN" && fields[0] != "ORAS") {
			continue
		}
		if fields[0] == "ORAS" && len(fields) == 4 && fields[len(fields)-1] == mirrorName {
			continue
		}
		t.Errorf("the step ran %q before the mirror's signature was read back; only a tagless `oras copy` to %s may reach Docker Hub before it, because every other copy leaves a tag there that nothing verifies yet:\n%s",
			line, mirrorName, output)
		return
	}
}

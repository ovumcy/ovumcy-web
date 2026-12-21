package publishorder

import (
	"crypto/sha256"
	"encoding/hex"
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
// `org.opencontainers.image.created` is hubSignedAt. The mirror step builds
// that referrer from the bundle, the subject's descriptor and its own
// timestamp; with the timestamp pinned to hubSignedAt, a step that builds it
// one byte differently from cosign pushes and reads another digest, which the
// ordered read of hubReferrerDigest refuses.
const (
	hubSubjectDigest  = "sha256:712efff38ae32ac55e9b13e71ac26f1e0d10bfe66ae7d86d4d2ceac7186cb5d5"
	hubSubjectType    = "application/vnd.oci.image.index.v1+json"
	hubSubjectSize    = "1611"
	hubReferrerDigest = "sha256:b5dbee0feb43955b2f5443f31bd1436b09accfcf64f7bccc78564f83b8f04c81"
	hubSignedAt       = 1797280977 // 2026-12-14T20:42:57Z
	hubBundleFixture  = "testdata/dockerhub-sign-bundle.json"
	emptyConfigDigest = "sha256:44136fa355b3678a1146ad16f7e8649e94fb4fc21fe77e8310c060f61caaff8a"
)

// hubOptions shapes the stand-in for Docker Hub and cosign that the mirror
// step's read-back runs against.
type hubOptions struct {
	// referrerMisses is how many reads of a pushed signature manifest answer
	// `not found` before Docker Hub holds it.
	referrerMisses int
	// readError, when set, is what every read of the signature manifest
	// prints instead of an answer: a refusal that is not an absence.
	readError string
	// pushError, when set, is what `oras manifest push` prints when Docker
	// Hub refuses the signature manifest.
	pushError string
	// pushesLost makes every push report success and store nothing — the
	// cosign v3 `--bundle` defect, moved to the push this step makes.
	pushesLost bool
	// verifyRefusal, when set, is what `cosign verify-blob-attestation`
	// prints when it refuses the bundle.
	verifyRefusal string
	// servedRefusal, when set, is what `cosign verify-blob-attestation`
	// prints when it refuses the bundle as Docker Hub serves it: the second
	// verification, the one over the fetched bytes, and only that one.
	servedRefusal string
	// servedCorrupt makes every by-digest read answer bytes that do not hash
	// to the digest asked for.
	servedCorrupt bool
	// servedBundleCorrupt corrupts only blob reads: the signature manifest
	// hashes true and the bundle it names does not.
	servedBundleCorrupt bool
	// signConflicts is how many `cosign sign` calls answer Rekor's 409 and
	// write no bundle, as cosign v3 aborts on it.
	signConflicts int
	// signError, when set, is what every `cosign sign` call prints when it
	// fails on something other than a 409.
	signError string
}

// rekorConflict is how cosign v3 reports Rekor's 409 when its own HTTP retry
// re-posts an entry whose first POST landed.
const rekorConflict = `Error: signing: [POST /api/v1/log/entries][409] createLogEntryConflict  &{Code:409 Message:"an equivalent entry already exists in the transparency log"}`

// dockerHubShims returns `cosign`, `oras`, `date` and `python3` as shell
// functions. `cosign sign --bundle` writes the real bundle to its file and
// uploads nothing, as cosign v3 does. Docker Hub is a store: the subject read
// answers the descriptor of whatever `$DIGEST` the step was handed; a blob
// push stores the bytes under the digest they hash to and refuses any other; a
// manifest push is refused unless it hashes to its digest and every blob it
// names is stored; every other by-digest read answers only what was pushed
// before it — the stored bytes themselves for `--output` — and `not found` in
// oras's words otherwise. `python3` is the real interpreter, which the step
// reads the fetched manifest with.
func dockerHubShims(t *testing.T, options hubOptions) string {
	t.Helper()

	python := requirePython(t)
	absolute, err := filepath.Abs(hubBundleFixture)
	if err != nil {
		t.Fatalf("resolve %s: %v", hubBundleFixture, err)
	}
	bundle := filepath.ToSlash(absolute)
	lost, corrupt, corruptBundle := "", "", ""
	if options.servedBundleCorrupt {
		corruptBundle = "1"
	}
	if options.pushesLost {
		lost = "1"
	}
	if options.servedCorrupt {
		corrupt = "1"
	}

	return strings.Join([]string{
		`hub_reads=0`,
		`hub_verifies=0`,
		`hub_signs=0`,
		`hub_stored=" "`,
		`hub_dir="$(mktemp -d)"`,
		`hub_digest() { printf 'sha256:%s' "$(sha256sum < "$1" | cut -d' ' -f1)"; }`,
		`hub_store() { [ -n ` + shellQuote(lost) + ` ] && return 0; hub_stored="${hub_stored}$1 "; cp "$2" "${hub_dir}/${1#sha256:}"; }`,
		`hub_serve() { cp "${hub_dir}/${1#sha256:}" "$2"; [ -z ` + shellQuote(corrupt) + ` ] || printf ' ' >> "$2"; }`,
		// A Windows interpreter ends its lines with CRLF; the runner's does not.
		`python3() { ` + shellQuote(filepath.ToSlash(python)) + ` "$@" | tr -d '\r'; }`,
		`date() { if [ "$*" = "-u +%s" ]; then printf '%s\n' ` + strconv.FormatInt(hubSignedAt, 10) + `; else command date "$@"; fi; }`,
		`cosign() {`,
		`  printf 'COSIGN %s\n' "$*" >&2`,
		`  local previous="" argument`,
		`  case "$1" in`,
		`    sign)`,
		`      hub_signs=$(( hub_signs + 1 ))`,
		`      if [ -n ` + shellQuote(options.signError) + ` ]; then printf '%s\n' ` + shellQuote(options.signError) + ` >&2; return 1; fi`,
		`      if [ "$hub_signs" -le ` + strconv.Itoa(options.signConflicts) + ` ]; then printf '%s\n' ` + shellQuote(rekorConflict) + ` >&2; return 1; fi`,
		`      for argument in "$@"; do [ "$previous" = --bundle ] && cp ` + shellQuote(bundle) + ` "$argument"; previous="$argument"; done ;;`,
		`    verify-blob-attestation)`,
		`      hub_verifies=$(( hub_verifies + 1 ))`,
		`      if [ -n ` + shellQuote(options.verifyRefusal) + ` ]; then printf '%s\n' ` + shellQuote(options.verifyRefusal) + ` >&2; return 1; fi`,
		`      if [ "$hub_verifies" -ge 2 ] && [ -n ` + shellQuote(options.servedRefusal) + ` ]; then printf '%s\n' ` + shellQuote(options.servedRefusal) + ` >&2; return 1; fi ;;`,
		`  esac`,
		`}`,
		`oras() {`,
		`  printf 'ORAS %s\n' "$*" >&2`,
		`  local ref wanted file named out=""`,
		`  case "$1 $2" in`,
		`    "blob push")`,
		`      ref="$3" file="$4"`,
		`      if [ "$(hub_digest "$file")" != "${ref##*@}" ]; then printf 'Error: %s: digest mismatch\n' "$ref" >&2; return 1; fi`,
		`      hub_store "${ref##*@}" "$file"; return 0 ;;`,
		`    "manifest push")`,
		`      ref="$5" file="$6"`,
		`      if [ -n ` + shellQuote(options.pushError) + ` ]; then printf '%s\n' ` + shellQuote(options.pushError) + ` >&2; return 1; fi`,
		`      if [ "$(hub_digest "$file")" != "${ref##*@}" ]; then printf 'Error: %s: digest mismatch\n' "$ref" >&2; return 1; fi`,
		`      [ -n ` + shellQuote(lost) + ` ] && return 0`,
		`      for named in $(grep -o '"digest":"sha256:[0-9a-f]*"' "$file" | cut -d'"' -f4); do`,
		`        [ "$named" = "$DIGEST" ] && continue`,
		`        case "$hub_stored" in *" $named "*) ;; *) printf 'Error response from registry: MANIFEST_BLOB_UNKNOWN: %s\n' "$named" >&2; return 1 ;; esac`,
		`      done`,
		`      hub_store "${ref##*@}" "$file"; return 0 ;;`,
		`    "manifest fetch"|"blob fetch")`,
		`      case "$3" in`,
		`        --descriptor) ref="$4" ;;`,
		`        --output) out="$4" ref="$5" ;;`,
		`        *) printf 'Error: the shim reads only --descriptor and --output, not %s\n' "$3" >&2; return 1 ;;`,
		`      esac ;;`,
		`    *) return 0 ;;`,
		`  esac`,
		`  wanted="${ref##*@}"`,
		`  if [ "$wanted" = "$DIGEST" ] && [ -z "$out" ]; then`,
		`    printf '{"mediaType":"%s","digest":"%s","size":%s}\n' ` + shellQuote(hubSubjectType) + ` "$wanted" ` + hubSubjectSize,
		`    return 0`,
		`  fi`,
		`  if [ -n ` + shellQuote(options.readError) + ` ]; then printf '%s\n' ` + shellQuote(options.readError) + ` >&2; return 1; fi`,
		`  case "$hub_stored" in`,
		`    *" $wanted "*)`,
		`      [ "$1" = manifest ] && hub_reads=$(( hub_reads + 1 ))`,
		`      if [ "$1" = blob ] || [ "$hub_reads" -gt ` + strconv.Itoa(options.referrerMisses) + ` ]; then`,
		`        if [ "$1" = blob ] && [ -n "$out" ] && [ -n ` + shellQuote(corruptBundle) + ` ]; then hub_serve "$wanted" "$out"; printf ' ' >> "$out"; return 0; fi`,
		`        if [ -n "$out" ]; then hub_serve "$wanted" "$out"; else printf '{"mediaType":"application/vnd.oci.image.manifest.v1+json","digest":"%s","size":877}\n' "$wanted"; fi`,
		`        return 0`,
		`      fi ;;`,
		`  esac`,
		`  printf 'Error response from registry: failed to find "%s": %s: not found\n' "$ref" "$ref" >&2`,
		`  return 1`,
		`}`,
	}, "\n")
}

// verifyLine is the bundle verification the step makes, before the push and
// again over what Docker Hub serves, on digest under identity; the bundle's
// path is mktemp's and sits between the two halves. Both are bound to the
// run's commit.
func verifyLine(digest, identity string) []string {
	return []string{
		"COSIGN verify-blob-attestation --new-bundle-format --bundle ",
		" --type https://sigstore.dev/cosign/sign/v1 --digest " + strings.TrimPrefix(digest, "sha256:") +
			" --digestAlg sha256 --certificate-identity-regexp " + identity +
			" --certificate-oidc-issuer https://token.actions.githubusercontent.com" +
			" --certificate-github-workflow-sha " + mirrorRunSHA + "\n",
	}
}

// mirrorRunSHA stands in for `github.sha` in the mirror step.
const mirrorRunSHA = "5049126aa1b2c3d4e5f60718293a4b5c6d7e8f90"

// signedLines is the read-back as the step must run it on digest under
// identity, in order: the signing call keeping its bundle, the bundle verified
// against the signer, the subject read, and the referrer pushed — bundle,
// empty config, manifest — to Docker Hub. Temporary paths are mktemp's, so the
// lines are matched around them.
func signedLines(digest, identity, bundleDigest, referrer string) []string {
	lines := []string{
		"COSIGN sign --yes --bundle ",
		" " + mirrorName + "@" + digest + "\n",
	}
	lines = append(lines, verifyLine(digest, identity)...)
	return append(lines,
		"ORAS manifest fetch --descriptor "+mirrorName+"@"+digest+"\n",
		"ORAS blob push "+mirrorName+"@"+bundleDigest+" ",
		"ORAS blob push "+mirrorName+"@"+emptyConfigDigest+" ",
		"ORAS manifest push --media-type application/vnd.oci.image.manifest.v1+json "+mirrorName+"@"+referrer+" ",
	)
}

// servedLines is what the step must do once Docker Hub holds the referrer:
// fetch the bundle that referrer names, by its digest, and verify THOSE bytes
// under the same signer.
func servedLines(digest, identity, bundleDigest string) []string {
	return append([]string{"ORAS blob fetch --output ", " " + mirrorName + "@" + bundleDigest + "\n"},
		verifyLine(digest, identity)...)
}

// referrerRead is the read that settles whether Docker Hub holds the
// signature: the referrer, fetched by its own digest into a file.
const referrerRead = " " + mirrorName + "@" + hubReferrerDigest + "\n"

// fixtureBundleDigest is the digest of the real bundle's bytes as checked out.
func fixtureBundleDigest(t *testing.T) string {
	t.Helper()
	body, err := os.ReadFile(hubBundleFixture)
	if err != nil {
		t.Fatalf("read %s: %v", hubBundleFixture, err)
	}
	sum := sha256.Sum256(body)
	return "sha256:" + hex.EncodeToString(sum[:])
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

	// The real subject: the step builds the signature manifest over
	// it, and only the real subject yields the real referrer's digest.
	digest := hubSubjectDigest

	// `cosign`, `oras` and `date` are shadowed rather than stubbed per
	// endpoint: what this step owes is WHICH invocations it makes and IN WHICH
	// ORDER, and the arguments are the whole of that. dockerHubShims says
	// what each answers.
	preamble := func(options hubOptions) string {
		return `gh() { printf 'GH %s\n' "$*" >&2; if [ -n "${GH_FAIL:-}" ]; then return 1; fi; printf '%s\n' "${GH_REFS-refs/tags/v2.0.0}"; }` + "\n" +
			`sleep() { :; }` + "\n" +
			highestTagExports + "\n" +
			dockerHubShims(t, options)
	}

	aliases := func(tags ...string) []string {
		var lines []string
		for _, tag := range tags {
			lines = append(lines, "COSIGN copy --force "+imageName+"@"+digest+" "+mirrorName+":"+tag)
		}
		return lines
	}
	// The real referrer's digest is what the step pushes and reads: built
	// from the real bundle, subject and second, it must come out
	// byte-identical to what cosign wrote to Docker Hub.
	readBack := func(referrerReads int, tags ...string) []string {
		lines := append([]string{"ORAS copy " + imageName + "@" + digest + " " + mirrorName},
			signedLines(digest, identityRegexp, fixtureBundleDigest(t), hubReferrerDigest)...)
		for range referrerReads {
			lines = append(lines, referrerRead)
		}
		lines = append(lines, servedLines(digest, identityRegexp, fixtureBundleDigest(t))...)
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
		// wantVerifyCalls, when set, is exactly how many times the bundle
		// may be verified: a refusal that is an ANSWER is asked once.
		wantVerifyCalls int
		// wantSignCalls, when set, is exactly how many times the mirror is
		// signed; noVerify says no bundle may be verified at all.
		wantSignCalls int
		noVerify      bool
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
			tagRefs:    imageName + ":v2.0.0\n" + imageName + ":main",
			wantCosign: readBack(1, "v2.0.0", "main"),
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
			// The push reported success and Docker Hub holds nothing under
			// its digest. The manifest is on Docker Hub by then — under no
			// alias, which is what makes this a red run rather than a
			// published mirror nobody can verify.
			name:                "the signature manifest never appears",
			tagRefs:             imageName + ":v2.0.0\n" + imageName + ":main",
			hub:                 hubOptions{referrerMisses: verifyAttempts},
			refusedAfterSigning: true,
			wantRefusal:         "carries no signature this repository issued",
		},
		{
			// What broke run 49423566028: every call reports success and
			// nothing reaches Docker Hub. The read-back is a read of the
			// store, so a signature that was never uploaded is never found.
			name:                "the pushes report success and upload nothing",
			tagRefs:             imageName + ":v2.0.0",
			hub:                 hubOptions{pushesLost: true},
			refusedAfterSigning: true,
			wantRefusal:         "carries no signature this repository issued",
		},
		{
			// Docker Hub refusing the referrer is an answer, not an absence.
			name:                "Docker Hub refuses the signature manifest",
			tagRefs:             imageName + ":v2.0.0",
			hub:                 hubOptions{pushError: "Error response from registry: DENIED: requested access to the resource is denied"},
			refusedAfterSigning: true,
			wantRefusal:         "pushing the signature of",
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
			// The file this runner kept verified; what Docker Hub serves does
			// not. The fetched bundle is the one an operator reads, so it is
			// the verdict, and no alias is written on the kept copy's word.
			name:                "the signature Docker Hub serves does not verify",
			tagRefs:             imageName + ":v2.0.0",
			hub:                 hubOptions{servedRefusal: "none of the signatures were verified against the certificate identity"},
			refusedAfterSigning: true,
			wantVerifyCalls:     2,
			wantRefusal:         "the signature Docker Hub serves for",
		},
		{
			// Bytes that do not hash to the digest asked for are not the
			// referrer this step pushed, whatever they say.
			name:                "Docker Hub serves bytes other than the digest asked for",
			tagRefs:             imageName + ":v2.0.0",
			hub:                 hubOptions{servedCorrupt: true},
			refusedAfterSigning: true,
			wantRefusal:         "answered " + mirrorName + "@" + hubReferrerDigest + " with bytes that do not hash to that digest",
		},
		{
			// The referrer is intact and the bundle it names is not: the
			// bundle's own hash is checked, not taken on the manifest's word.
			name:                "Docker Hub serves a bundle other than the digest asked for",
			tagRefs:             imageName + ":v2.0.0",
			hub:                 hubOptions{servedBundleCorrupt: true},
			refusedAfterSigning: true,
			wantRefusal:         "answered " + mirrorName + "@" + fixtureBundleDigest(t) + " with bytes that do not hash to that digest",
		},
		{
			// Rekor's 409 leaves no bundle behind, so the mirror is signed
			// again, and the bundle the third call keeps is verified as any.
			name:          "Rekor answers 409 twice and the third signature lands",
			tagRefs:       imageName + ":v2.0.0",
			hub:           hubOptions{signConflicts: 2},
			wantSignCalls: 3,
			wantCosign:    readBack(1, "v2.0.0"),
		},
		{
			name:                "Rekor answers 409 on every attempt",
			tagRefs:             imageName + ":v2.0.0",
			hub:                 hubOptions{signConflicts: 3},
			refusedAfterSigning: true,
			wantSignCalls:       3,
			noVerify:            true,
			wantRefusal:         "hit a transparency-log conflict three times",
		},
		{
			// Only a 409 is asked again; any other failure is an answer.
			name:                "signing fails on something other than a 409",
			tagRefs:             imageName + ":v2.0.0",
			hub:                 hubOptions{signError: "Error: signing: getting signer: fetching ID token: 403 Forbidden"},
			refusedAfterSigning: true,
			wantSignCalls:       1,
			noVerify:            true,
			wantRefusal:         "not on a registry's rate limit or a transparency-log conflict",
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

			command := runBashScript(t, bash, job, mirrorStep, preamble(hub)+"\n"+script)
			command.Env = append(os.Environ(),
				"DIGEST="+digest,
				"TAG_REFS="+testCase.tagRefs,
				"IMAGE_NAME="+imageName,
				"MIRROR_NAME="+mirrorName,
				"IDENTITY_REGEXP="+identity,
				"RUN_SHA="+mirrorRunSHA,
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

			if testCase.wantSignCalls > 0 {
				if got := strings.Count(string(output), "COSIGN sign "); got != testCase.wantSignCalls {
					t.Errorf("the step signed the mirror %d time(s), want %d:\n%s", got, testCase.wantSignCalls, output)
				}
			}
			if testCase.noVerify && strings.Contains(string(output), "COSIGN verify-blob-attestation ") {
				t.Errorf("the step verified a bundle no signing call kept:\n%s", output)
			}

			if testCase.wantVerifyCalls > 0 {
				if got := strings.Count(string(output), "COSIGN verify-blob-attestation "); got != testCase.wantVerifyCalls {
					t.Errorf("the step verified the bundle %d time(s), want %d — a refusal that is an answer must not be asked again:\n%s",
						got, testCase.wantVerifyCalls, output)
				}
				if testCase.wantVerifyCalls == 1 && strings.Contains(string(output), referrerRead) {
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

// TestTheMirrorReadBackFindsNoSignatureTheStepDidNotPush runs the mirror step
// with its pushes turned into no-ops — the step as #1496 shipped it, trusting
// `cosign sign --bundle` to upload. The read-back must refuse it: a read that
// succeeds without the push is a read of something other than Docker Hub.
func TestTheMirrorReadBackFindsNoSignatureTheStepDidNotPush(t *testing.T) {
	job := workflowfile.Job(t, publishWorkflow, publishJob)
	bash := requireBash(t)
	script := stepScript(t, job, mirrorStep)
	for _, push := range []string{"oras blob push", "oras manifest push"} {
		if !strings.Contains(script, push) {
			t.Fatalf("the mirror step no longer runs %q, so nothing uploads the signature cosign v3 only writes to a file", push)
		}
		script = strings.ReplaceAll(script, push, ": "+push)
	}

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
		t.Fatalf("the step published a mirror whose signature it never pushed:\n%s", output)
	}
	requireRefusalReason(t, string(output), "carries no signature this repository issued")
	requireNoMirrorTagBeforeTheSignature(t, string(output))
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

// TestTheMirrorLeavesAnAliasThatAlreadyNamesTheSignedDigestAlone runs the
// alias loop against a Docker Hub whose tags answer a descriptor read as the
// case says. A tag already on the signed digest is not copied again (Docker
// Hub's tag immutability makes a same-digest rewrite undocumented ground);
// every other answer — an absent tag, a refused read, another digest — still
// copies, because a failed read must never skip a write.
func TestTheMirrorLeavesAnAliasThatAlreadyNamesTheSignedDigestAlone(t *testing.T) {
	job := workflowfile.Job(t, publishWorkflow, publishJob)
	bash := requireBash(t)
	script := stepScript(t, job, mirrorStep)

	const otherDigest = "sha256:" + "ffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff"

	// aliasShim answers the descriptor read of `<mirror>:<tag>` from the
	// per-tag mode variable and hands every other call to the Docker Hub shim.
	aliasShim := strings.Join([]string{
		`eval "hub_$(declare -f oras)"`,
		`oras() {`,
		`  if [ "$1 $2 $3" = "manifest fetch --descriptor" ]; then`,
		`    case "$4" in`,
		`      *:v2.0.0|*:main)`,
		`        printf 'ORAS %s\n' "$*" >&2`,
		`        local mode`,
		`        if [ "${4##*:}" = main ]; then mode="$LATEST_MODE"; else mode="$VERSION_MODE"; fi`,
		`        case "$mode" in`,
		`          same) printf '{"mediaType":"application/vnd.oci.image.index.v1+json","digest":"%s","size":1611}\n' "$DIGEST"; return 0 ;;`,
		`          other) printf '{"mediaType":"application/vnd.oci.image.index.v1+json","digest":"` + otherDigest + `","size":1611}\n'; return 0 ;;`,
		`          pretty) printf '{\n  "mediaType": "application/vnd.oci.image.index.v1+json",\n  "digest": "%s",\n  "size": 1611,\n  "annotations": {"a": "b"}\n}\n' "$DIGEST"; return 0 ;;`,
		`          error) printf 'Error: 429 toomanyrequests\n' >&2; return 1 ;;`,
		`          *) printf 'Error response from registry: %s: not found\n' "$4" >&2; return 1 ;;`,
		`        esac ;;`,
		`    esac`,
		`  fi`,
		`  hub_oras "$@"`,
		`}`,
	}, "\n")

	for _, testCase := range []struct {
		name        string
		version     string
		latest      string
		wantCopied  []string
		wantSkipped []string
	}{
		{name: "both aliases already name the signed digest", version: "same", latest: "same", wantSkipped: []string{"v2.0.0", "main"}},
		{name: "a descriptor read in another JSON layout", version: "pretty", latest: "same", wantSkipped: []string{"v2.0.0", "main"}},
		{name: "an alias is absent", version: "absent", latest: "same", wantCopied: []string{"v2.0.0"}, wantSkipped: []string{"main"}},
		{name: "an alias names another digest", version: "same", latest: "other", wantCopied: []string{"main"}, wantSkipped: []string{"v2.0.0"}},
		{name: "the read of an alias fails", version: "error", latest: "same", wantCopied: []string{"v2.0.0"}, wantSkipped: []string{"main"}},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			preamble := `gh() { printf '%s\n' refs/tags/v2.0.0; }` + "\n" +
				`sleep() { :; }` + "\n" +
				highestTagExports + "\n" +
				dockerHubShims(t, hubOptions{}) + "\n" + aliasShim
			command := runBashScript(t, bash, job, mirrorStep, preamble+"\n"+script)
			command.Env = append(os.Environ(),
				"DIGEST="+hubSubjectDigest,
				"TAG_REFS="+imageName+":v2.0.0\n"+imageName+":main",
				"IMAGE_NAME="+imageName,
				"MIRROR_NAME="+mirrorName,
				"IDENTITY_REGEXP="+identityRegexp,
				"RUN_SHA="+mirrorRunSHA,
				"VERSION_MODE="+testCase.version,
				"LATEST_MODE="+testCase.latest,
				"GITHUB_OUTPUT=/dev/null",
				"GITHUB_REPOSITORY=ovumcy/ovumcy-web",
				"REF_TYPE=tag",
				"REF_NAME=v2.0.0",
				"VERIFY_ATTEMPTS="+strconv.Itoa(verifyAttempts),
				"VERIFY_DELAY_SECONDS=0",
				"RATE_LIMIT_ATTEMPTS=1",
				"RATE_LIMIT_DELAY_SECONDS=0",
			)
			output, err := command.CombinedOutput()
			if err != nil {
				t.Fatalf("the step failed: %v\n%s", err, output)
			}
			text := string(output)
			copyLine := func(tag string) string {
				return "COSIGN copy --force " + imageName + "@" + hubSubjectDigest + " " + mirrorName + ":" + tag + "\n"
			}
			for _, tag := range testCase.wantCopied {
				if !strings.Contains(text, copyLine(tag)) {
					t.Errorf("the alias %s was not copied, and its read gave no match for the signed digest:\n%s", tag, text)
				}
			}
			for _, tag := range testCase.wantSkipped {
				if strings.Contains(text, copyLine(tag)) {
					t.Errorf("the alias %s was copied though it already names the signed digest:\n%s", tag, text)
				}
				if !strings.Contains(text, mirrorName+":"+tag+" already names "+hubSubjectDigest) {
					t.Errorf("the alias %s was not skipped for naming the signed digest:\n%s", tag, text)
				}
			}
		})
	}
}

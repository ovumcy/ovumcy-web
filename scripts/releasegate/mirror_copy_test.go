package releasegate

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/ovumcy/ovumcy-web/scripts/workflowfile"
)

// The Docker Hub mirror is the last leg of the release this package gates: a
// tag that passed the gate and was signed on GHCR crosses there by digest
// under no tag (`oras copy` to the bare repository), is signed and read back,
// and only then is aliased by `cosign copy`. Twice on 2026-09-29 (runs
// 36512010639, 36512597460) the copy was refused with Docker Hub's 429 during
// a merge burst, once on the cross-registry copy and once on an alias. Every
// registry call in the step now asks again on that one verdict — the copies,
// the signing call and the read-back alike, in cosign's words or oras's
// lower-case ones; these cases hold it to asking on nothing else, to failing
// the run when the throttle outlasts the budget, and to naming the throttle
// rather than a signer when the read-back is the call it refuses.
const (
	mirrorJob      = "publish"
	mirrorStepName = "Mirror the signed digest to Docker Hub"

	mirrorImage    = "ghcr.io/example/app"
	mirrorName     = "docker.io/example/app"
	mirrorDigest   = "sha256:7c4fe266e670ecb5e2ae77786014ad88feff5f838fba754aaf88cba6a85dd54c"
	mirrorIdentity = `^https://github\.com/example/app/\.github/workflows/docker-image\.yml@`
	oidcIssuer     = "https://token.actions.githubusercontent.com"
	// The run's commit: the read-back's last argument, which the shim picks a
	// refused call by.
	mirrorRunSHA = "5049126aa1b2c3d4e5f60718293a4b5c6d7e8f90"

	// The fixture's own budget; the shipped one waits minutes on purpose and
	// is TestTheShippedMirrorCopyBudgetActuallyWaits's subject.
	mirrorCopyAttempts = 3

	// The two shapes the throttle took in the logs: a GET, whose body names
	// it, and a HEAD, which has no body and leaves only the status line.
	throttledGet  = "Error: GET https://index.docker.io/v2/example/app/manifests/sha256:8690088dccfecc39469336046c3e63c5813302a169e3b1d1dcbaf1544446fa5b: TOOMANYREQUESTS: You have reached your unauthenticated pull rate limit. https://www.docker.com/increase-rate-limit"
	throttledHead = "Error: HEAD https://index.docker.io/v2/example/app/manifests/sha256-028c9d860666078391c016835015b35a72a8db41420e68a4f0e3e3096db92c69: unexpected status code 429 Too Many Requests (HEAD responses have no body, use GET for details)"
	// An answer that is not the throttle, over a digest that happens to hold
	// `429`: matched on the digits alone, it would be retried.
	unknownManifest = "Error: GET https://index.docker.io/v2/example/app/manifests/sha256:4290aa: MANIFEST_UNKNOWN: manifest unknown"
	// oras words the same throttle in lower case, with the status code in
	// its own phrasing rather than cosign's `429 Too Many Requests`.
	orasThrottled = "Error response from registry: PUT \"https://registry-1.docker.io/v2/example/app/manifests/sha256:7c4f\": response status code 429: toomanyrequests: You have reached your rate limit"
)

func TestTheMirrorCopyRetriesOnlyDockerHubsRateLimit(t *testing.T) {
	bash := bashPath(t)
	requireWorkingBash(t, bash)
	block := mirrorStepBlock(t)
	script := runScript(t, mirrorStepName, block)

	crossRegistry := "ORAS copy " + mirrorImage + "@" + mirrorDigest + " " + mirrorName
	latestAlias := "COSIGN copy --force " + mirrorImage + "@" + mirrorDigest + " " + mirrorName + ":main"
	// The bundle path is mktemp's, so the lines are matched up to and past it.
	signed := "COSIGN sign --yes --bundle "
	readBack := "--digestAlg sha256 --certificate-identity-regexp " + mirrorIdentity + " --certificate-oidc-issuer " + oidcIssuer + " --certificate-github-workflow-sha " + mirrorRunSHA

	for _, testCase := range []struct {
		name string
		// tool, verb and failDest pick the call the registry refuses — the
		// shim's own prefix (`COSIGN` unless set), the subcommand and its last
		// argument — failures how many times, and message what the tool
		// prints when it does.
		tool     string
		verb     string
		failDest string
		failures int
		message  string
		// wantCalls is how many times the refused call may run: every
		// attempt of the budget for the throttle, one for anything else.
		wantCalls int
		// wantSleeps is every pause the step takes, in order: one between
		// attempts, growing with the attempt, none after the last.
		wantSleeps  []string
		wantRefusal string
		wantOrdered []string
		// wantAbsent is output the step must not produce at all.
		wantAbsent []string
	}{
		{
			name:        "the cross-registry copy is throttled, then accepted",
			tool:        "ORAS",
			verb:        "copy",
			failDest:    mirrorName,
			failures:    mirrorCopyAttempts - 1,
			message:     throttledGet,
			wantCalls:   mirrorCopyAttempts,
			wantSleeps:  []string{"SLEEP 1", "SLEEP 2"},
			wantOrdered: []string{crossRegistry, "SLEEP 1", crossRegistry, "SLEEP 2", crossRegistry, signed, latestAlias},
		},
		{
			// oras's own wording of the throttle: lower case, and no
			// `429 Too Many Requests` phrase for a case-sensitive match to
			// find. Read as anything but the throttle it would fail the run
			// on the first refusal.
			name:        "the cross-registry copy is throttled in oras's words, then accepted",
			tool:        "ORAS",
			verb:        "copy",
			failDest:    mirrorName,
			failures:    1,
			message:     orasThrottled,
			wantCalls:   2,
			wantSleeps:  []string{"SLEEP 1"},
			wantOrdered: []string{crossRegistry, "SLEEP 1", crossRegistry, signed, readBack, latestAlias},
		},
		{
			name:        "an alias copy is throttled on a HEAD, then accepted",
			verb:        "copy",
			failDest:    mirrorName + ":main",
			failures:    1,
			message:     throttledHead,
			wantCalls:   2,
			wantSleeps:  []string{"SLEEP 1"},
			wantOrdered: []string{crossRegistry, signed, latestAlias, "SLEEP 1", latestAlias},
		},
		{
			name:        "the throttle outlasts the budget before anything is signed",
			tool:        "ORAS",
			verb:        "copy",
			failDest:    mirrorName,
			failures:    mirrorCopyAttempts * 10,
			message:     throttledGet,
			wantCalls:   mirrorCopyAttempts,
			wantSleeps:  []string{"SLEEP 1", "SLEEP 2"},
			wantRefusal: "rate limit on all",
		},
		{
			name:        "the throttle outlasts the budget on an alias",
			verb:        "copy",
			failDest:    mirrorName + ":main",
			failures:    mirrorCopyAttempts * 10,
			message:     throttledHead,
			wantCalls:   mirrorCopyAttempts,
			wantSleeps:  []string{"SLEEP 1", "SLEEP 2"},
			wantRefusal: "rate limit on all",
		},
		{
			name:        "a refusal that is not the throttle is asked once",
			tool:        "ORAS",
			verb:        "copy",
			failDest:    mirrorName,
			failures:    mirrorCopyAttempts * 10,
			message:     unknownManifest,
			wantCalls:   1,
			wantRefusal: "not on a registry's rate limit",
		},
		{
			name:        "the signing call is throttled, then accepted",
			verb:        "sign",
			failDest:    mirrorName + "@" + mirrorDigest,
			failures:    1,
			message:     throttledGet,
			wantCalls:   2,
			wantSleeps:  []string{"SLEEP 1"},
			wantOrdered: []string{crossRegistry, signed, "SLEEP 1", signed, readBack, latestAlias},
		},
		{
			name:        "a signing refusal that is not the throttle is asked once",
			verb:        "sign",
			failDest:    mirrorName + "@" + mirrorDigest,
			failures:    mirrorCopyAttempts * 10,
			message:     unknownManifest,
			wantCalls:   1,
			wantRefusal: "not on a registry's rate limit",
			wantAbsent:  []string{readBack, latestAlias},
		},
		{
			// A throttled read-back is a slow registry, not a stranger's
			// signature: it is asked again past the limit, and publishes.
			name:     "the read-back is throttled, then accepted",
			verb:     "verify-blob-attestation",
			failDest: mirrorRunSHA,
			failures: mirrorCopyAttempts - 1,
			message:  throttledGet,
			// The budget's attempts on the kept bundle, then one more on the
			// bundle Docker Hub serves, which the throttle has let go by then.
			wantCalls:   mirrorCopyAttempts + 1,
			wantSleeps:  []string{"SLEEP 1", "SLEEP 2"},
			wantOrdered: []string{signed, readBack, "SLEEP 1", readBack, "SLEEP 2", readBack, "ORAS blob fetch --output ", readBack, latestAlias},
			wantAbsent:  []string{"signer identity"},
		},
		{
			name:        "the throttle outlasts the budget on the read-back",
			verb:        "verify-blob-attestation",
			failDest:    mirrorRunSHA,
			failures:    mirrorCopyAttempts * 10,
			message:     throttledGet,
			wantCalls:   mirrorCopyAttempts,
			wantSleeps:  []string{"SLEEP 1", "SLEEP 2"},
			wantRefusal: "rate limit on all",
			wantAbsent:  []string{"signer identity", latestAlias},
		},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			tool := testCase.tool
			if tool == "" {
				tool = "COSIGN"
			}

			// The sleep shim records each pause instead of taking it, so the
			// fixture runs the shipped arithmetic at a one-second unit without
			// waiting on it.
			preamble := `calls=0` + "\n" +
				`store="$(mktemp -d)"` + "\n" +
				`sleep() { printf 'SLEEP %s\n' "$*" >&2; }` + "\n" +
				// The alias is `main`: the step refuses a list carrying `latest`,
				// which only promote-latest.yml writes.
				`gh() { printf 'refs/tags/v2.0.0\n'; }` + "\n" +
				// The question runs the checked-in script in a child bash, which
				// sees the shims only when they are exported.
				`export -f gh sleep` + "\n" +
				// One shim behind both tools, so the refused call is picked by
				// the tool as well as by its subcommand and destination.
				`registry_call() { local tool="$1"; shift; printf '%s %s\n' "$tool" "$*" >&2; ` +
				`if [ "$tool" = ` + shellQuote(tool) + ` ] && [ "$1" = ` + shellQuote(testCase.verb) + ` ] && [ "${@: -1}" = ` + shellQuote(testCase.failDest) + ` ]; then calls=$(( calls + 1 )); ` +
				`if [ "$calls" -le ` + strconv.Itoa(testCase.failures) + ` ]; then printf '%s\n' ` + shellQuote(testCase.message) + ` >&2; return 1; fi; fi; ` +
				// A push keeps its bytes under the digest it names, and a read
				// `--output` answers them back; a `--descriptor` read answers the
				// descriptor of what it asked for, which is all the step needs to
				// find its subject. Which digests those are is publishorder's.
				`if [ "$tool $1 $2" = "ORAS blob push" ] || [ "$tool $1 $2" = "ORAS manifest push" ]; then local ref="${@: -2:1}"; cp "${@: -1}" "${store}/${ref##*@}"; fi; ` +
				`if [ "$tool $2 $3" = "ORAS fetch --output" ]; then local ref="${@: -1}"; cp "${store}/${ref##*@}" "$4"; ` +
				`elif [ "$tool $1 $2" = "ORAS manifest fetch" ]; then local ref="${@: -1}"; ` +
				`printf '{"mediaType":"application/vnd.oci.image.index.v1+json","digest":"%s","size":1}\n' "${ref##*@}"; fi; ` +
				`return 0; }` + "\n" +
				// The step reads the fetched manifest with the real interpreter.
				`python3() { ` + shellQuote(pythonPath(t)) + ` "$@" | tr -d '\r'; }` + "\n" +
				`cosign() { registry_call COSIGN "$@"; }` + "\n" +
				`oras() { registry_call ORAS "$@"; }`

			output, err := runStepScript(t, bash, mirrorStepName, block, preamble+"\n"+script, "", append(os.Environ(),
				"DIGEST="+mirrorDigest,
				"TAG_REFS="+mirrorImage+":main",
				"IMAGE_NAME="+mirrorImage,
				"MIRROR_NAME="+mirrorName,
				"IDENTITY_REGEXP="+mirrorIdentity,
				"RUN_SHA="+mirrorRunSHA,
				"GITHUB_OUTPUT=/dev/null",
				"GITHUB_REPOSITORY=ovumcy/ovumcy-web",
				"GITHUB_WORKSPACE="+checkoutRoot(t),
				"REF_TYPE=tag",
				"REF_NAME=v2.0.0",
				"VERIFY_ATTEMPTS=1",
				"VERIFY_DELAY_SECONDS=0",
				"RATE_LIMIT_ATTEMPTS="+strconv.Itoa(mirrorCopyAttempts),
				"RATE_LIMIT_DELAY_SECONDS=1",
			))

			var sleeps []string
			for _, line := range strings.Split(output, "\n") {
				if strings.HasPrefix(line, "SLEEP ") {
					sleeps = append(sleeps, line)
				}
			}
			if !slices.Equal(sleeps, testCase.wantSleeps) {
				t.Errorf("the step paused %q, want %q:\n%s", sleeps, testCase.wantSleeps, output)
			}

			// Every copy, the cross-registry one and each alias, reads GHCR.
			refused := map[string]string{
				"COSIGN copy":                    "COSIGN copy --force " + mirrorImage + "@" + mirrorDigest + " " + testCase.failDest,
				"ORAS copy":                      crossRegistry,
				"COSIGN sign":                    signed,
				"COSIGN verify-blob-attestation": readBack,
			}[tool+" "+testCase.verb]
			if got := strings.Count(output, refused); got != testCase.wantCalls {
				t.Errorf("the step ran %q %d time(s), want %d:\n%s", refused, got, testCase.wantCalls, output)
			}

			for _, absent := range testCase.wantAbsent {
				if strings.Contains(output, absent) {
					t.Errorf("the step printed %q:\n%s", absent, output)
				}
			}

			if testCase.wantRefusal != "" {
				if err == nil {
					t.Fatalf("the step passed a mirror whose copy never landed:\n%s", output)
				}
				if !strings.Contains(output, "::error::") || !strings.Contains(output, testCase.wantRefusal) {
					t.Errorf("the step failed without saying %q:\n%s", testCase.wantRefusal, output)
				}
				if tool == "ORAS" && strings.Contains(output, signed) {
					t.Errorf("the step signed a mirror whose bytes never crossed:\n%s", output)
				}
				return
			}
			if err != nil {
				t.Fatalf("the step failed: %v\n%s", err, output)
			}
			rest := output
			for _, want := range testCase.wantOrdered {
				at := strings.Index(rest, want)
				if at < 0 {
					t.Fatalf("the step's cosign calls are not, in order, %q; missing %q after what came before:\n%s", testCase.wantOrdered, want, output)
				}
				rest = rest[at+len(want):]
			}
		})
	}
}

// TestTheShippedMirrorCopyBudgetActuallyWaits judges the numbers the workflow
// itself carries, which every case above overrides and none can speak for.
func TestTheShippedMirrorCopyBudgetActuallyWaits(t *testing.T) {
	env := mirrorStepEnv(t, mirrorStepBlock(t))

	for _, knob := range []struct {
		name    string
		atLeast int
		why     string
	}{
		{"RATE_LIMIT_ATTEMPTS", 2, "one attempt is the copy the throttle refused on runs 36512010639 and 36512597460"},
		{"RATE_LIMIT_DELAY_SECONDS", 1, "a zero pause spends the attempts inside the same second the throttle answered in"},
	} {
		raw, ok := env[knob.name]
		if !ok {
			t.Errorf("%s, step %q declares no %s. Declared: %v", gateWorkflow, mirrorStepName, knob.name, env)
			continue
		}
		value, err := strconv.Atoi(raw)
		if err != nil {
			t.Errorf("%s, step %q: %s is %q, which the step compares numerically: %v", gateWorkflow, mirrorStepName, knob.name, raw, err)
			continue
		}
		if value < knob.atLeast {
			t.Errorf("%s, step %q ships %s=%d, want at least %d — %s", gateWorkflow, mirrorStepName, knob.name, value, knob.atLeast, knob.why)
		}
	}
}

func mirrorStepBlock(t *testing.T) string {
	t.Helper()

	return workflowfile.Step(t, gateWorkflow, mirrorJob, workflowfile.Job(t, gateWorkflow, mirrorJob), mirrorStepName)
}

// mirrorStepEnv returns the step's literal `env:` entries; expression-valued
// ones are the harness's to supply.
func mirrorStepEnv(t *testing.T, block string) map[string]string {
	t.Helper()

	marker := "        env:\n"
	start := strings.Index(block, marker)
	if start < 0 {
		t.Fatalf("%s, step %q: no `env:` mapping", gateWorkflow, mirrorStepName)
	}

	env := map[string]string{}
	for _, line := range strings.Split(block[start+len(marker):], "\n") {
		if !strings.HasPrefix(line, "          ") {
			break
		}
		match := envEntry.FindStringSubmatch(strings.TrimPrefix(line, "          "))
		if match == nil || strings.Contains(match[2], "${{") {
			continue
		}
		env[match[1]] = strings.TrimSpace(match[2])
	}
	return env
}

// pythonPath is a working Python 3 for the step's JSON read, or a skip: a
// Windows `python3` can be the Store's stub, which runs nothing.
func pythonPath(t *testing.T) string {
	t.Helper()
	for _, name := range []string{"python3", "python"} {
		path, err := exec.LookPath(name)
		if err != nil {
			continue
		}
		if output, err := exec.Command(path, "--version").CombinedOutput(); err == nil && strings.HasPrefix(string(output), "Python 3") {
			return filepath.ToSlash(path)
		}
	}
	t.Skip("no working python3 or python on PATH")
	return ""
}

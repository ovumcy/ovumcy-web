# Testing & Quality

Ovumcy stores sensitive reproductive-health data, so correctness and privacy are
treated as features, not afterthoughts. This document describes how the project
is tested — and, just as importantly, how we verify that the tests themselves are
worth anything. Every claim here is backed by code in the repository and by CI.

## Layers

| Layer | What it checks | Where |
|-------|----------------|-------|
| **Unit** | Business/domain logic (cycle math, validation, policies) | `internal/services/*_test.go` |
| **Integration** | HTTP handlers against a real database, persistence correctness | `internal/api/*_test.go` |
| **End-to-end** | Real user flows in a browser; full suite on Chromium, cross-engine smoke spec on Firefox and WebKit | `e2e/*.spec.ts` (Playwright) |
| **Property-based** | Invariants of the cycle math over thousands of generated inputs | `internal/services/cycles_property_test.go` (`pgregory.net/rapid`) |
| **Fuzz** | Robustness of parsers/validators against arbitrary/invalid input | `policy_fuzz_test.go` and `input_fuzz_test.go` in `internal/services`, `input_fuzz_test.go` in `internal/api` (native Go fuzzing) |
| **Reference vectors** | Cycle predictions match the documented algorithm, number for number | `internal/services/cycles_reference_test.go` |

The Go suite runs to thousands of test functions across `internal/`, and the
browser suite is every `e2e/*.spec.ts` file — `playwright.config.ts` declares
only `testDir: 'e2e'`, with no `testMatch` or `testIgnore`, so the file listing
*is* the suite (full suite on Chromium; cross-engine smoke on Firefox and
WebKit). Exact figures are deliberately not written here: a number in prose
goes stale on the next batch of tests and nothing re-derives it. Ask the tree
instead:

```bash
grep -rE '^func Test[A-Z]' --include='*_test.go' internal | wc -l
find e2e -name '*.spec.ts' | wc -l
```

Tests favor behavior and persisted state over markup or implementation details.

## We test our tests

High coverage proves code *ran*, not that a test would *fail if the code broke*.
We close that gap with **mutation testing** ([gremlins](https://github.com/go-gremlins/gremlins)):
it injects faults into the production code and checks that at least one test
fails ("kills" the mutant). Surviving mutants reveal weak assertions.

- Run it locally: `scripts/mutation.sh baseline` (full) or `scripts/mutation.sh diff <ref>` (changed code only).
- A weekly CI job tracks the trend; it is advisory and never blocks a merge.
- Baseline scope now covers business-logic, security, and transport: `internal/services`, `internal/security`, and `internal/api`.
- **Mutation efficacy** (gremlins, killed / (killed + survived)), CI run [52344598956](https://github.com/ovumcy/ovumcy-web/actions/runs/52344598956) of 2026-12-28: `internal/services` **87.6%** (3112/3551), `internal/security` **95.3%** (282/296), and `internal/api` **96.4%** (1237/1283). Mutants that no test executes are not in these figures: 271, 12 and 144.
- The 439 survivors of that run in `internal/services` have all been looked at one by one: 219 were real gaps and now have a test, 200 are equivalent mutants, and 20 only change the scale ticks of the dashboard ring, which are decoration and get no test ([`.mutation/internal-services.md`](.mutation/internal-services.md)). The 14 in `internal/security` and the 46 in `internal/api` have not been looked at. The figures above are from before the new tests.
- The run of 2026-07-12 gave 93.3% (1529/1638), 97.8% (134/137) and 97.3% (649/667), after every survivor of the v1.8.0 baseline had been checked by hand. That check covers the code of July only. The two runs cannot be compared directly: there is about twice as much to mutate now (1753, 142 and 743 mutants in July; 3836, 309 and 1428 in December), and for `internal/services` and `internal/api` the way of measuring changed too, as described next. How much each of these moved the figures was not measured.
- `internal/api` is the slowest package to mutate — not the largest (`internal/services` has more non-test source lines) but the one whose tests are heavy DB integration — and it exceeds CI's 3h job timeout unsharded, so it runs as 12 file-subset shards (`internal_api_1`..`12`, a deterministic partition of the package's own files dealt by estimated mutation weight — see `scripts/mutation.sh`) merged into one `internal_api.json`. `internal/services` is sharded 7 ways on the same mechanism. In these shards a mutant runs only the tests that execute the mutated code (`scripts/mutationselect`), and the tests against Postgres are left out, so a mutant that only one of those would kill counts as survived or not covered. In July every mutant was judged by the whole package suite. Canonical efficacy comes only from the weekly clean-Linux job, never a local Windows run; per-package breakdowns live in [`.mutation/`](.mutation/).
- Statement coverage is lower than efficacy by design: mutation testing checks whether a test *fails when the code breaks*, not merely whether a line ran. In the July run the "not covered" mutants were dominated by package-level `const`/`var` declarations (which Go coverage never instruments) and the network-facing OIDC client (covered end-to-end).

When a surviving mutant is triaged, a *real* gap gets a new behavior test; an
*equivalent* mutant (one that cannot change any observable outcome — a log line,
an error string, an unreachable guard) is documented rather than papered over with
a brittle test. We do not chase a fake 100%.

## Security & supply chain

| Tool | Purpose |
|------|---------|
| `staticcheck` + `go vet` | Static analysis |
| [`gosec`](https://github.com/securego/gosec) | Go security (SAST), results in the GitHub Security tab |
| [`govulncheck`](https://golang.org/x/vuln) | Call-graph reachability gate — fails CI only on vulnerabilities the code actually reaches |
| [Trivy](https://trivy.dev) | Dependency and container image scanning (fails on HIGH/CRITICAL, fixed or not; waivers are dated in `.trivyignore.fs-gate.yaml`) |
| CycloneDX SBOM | Software bill of materials generated for the runtime image |

The runtime image is a `FROM scratch` multi-stage build running as a non-root
user, with pinned base-image digests and dependency versions. Test code never
ships in the image.

### Sealed-cookie codec coverage

Every live AEAD-sealed cookie purpose is exercised by
`internal/api/secure_cookie_codec_security_test.go`, which reads the roster from the package's own
`sealedCookieSpec` declarations rather than from a hand-kept list. Each purpose is bound to its own
AAD so a ciphertext from one cookie cannot be opened as another.
(WEB-77 removed `ovumcy_oidc_link_pending` along with the route it served, and WEB-40 round 3 added
`ovumcy_oidc_stepup_continue` to this sweep, which the codec had carried since the cross-site
step-up bounce shipped but this test file had not yet listed; a golden value sealed under the
removed purpose string still has to open, so it stays pinned in
`secure_cookie_codec_golden_test.go`'s backward-compat set below, not in the live-purposes table
here.)

| Cookie | Roundtrip | Cross-purpose rejection | Tamper detection |
|--------|:---------:|:----------------------:|:----------------:|
| `ovumcy_auth` | ✓ | ✓ | ✓ (auth-tag, body byte, nonce) |
| `ovumcy_flash` | ✓ | ✓ | †  |
| `ovumcy_flash_exempt` | ✓ | ✓ | †  |
| `ovumcy_recovery_code` | ✓ | ✓ | †  |
| `ovumcy_calendar_feed` | ✓ | ✓ | †  |
| `ovumcy_register_pickup` | ✓ | ✓ | †  |
| `ovumcy_reset_password` | ✓ | ✓ | †  |
| `ovumcy_oidc_auth` | ✓ | ✓ | †  |
| `ovumcy_oidc_stepup` | ✓ | ✓ | †  |
| `ovumcy_oidc_stepup_continue` | ✓ | ✓ | †  |
| `ovumcy_oidc_logout_bridge` | ✓ | ✓ | †  |
| `ovumcy_oidc_binder` | ✓ | ✓ | †  |
| `ovumcy_oidc_link_confirm` | ✓ | ✓ | †  |
| `ovumcy_totp_pending` | ✓ | ✓ | ✓  |
| `ovumcy_totp_setup` | ✓ | ✓ | ✓  |

† AES-256-GCM guarantees tamper detection for all purposes by construction; explicit tests cover
`ovumcy_auth` (three distinct mutation sites), `ovumcy_totp_pending`, and `ovumcy_totp_setup` as
representative high-value targets.

Backward-compatibility goldens: `internal/api/secure_cookie_codec_golden_test.go` holds sealed
values produced by the pre-consolidation codec for the eleven purposes that predate the
consolidation, plus one pinned under the current codec for `ovumcy_flash_exempt` (WEB-40), which
postdates it and so has no genuine pre-consolidation artifact to reuse — twelve entries in total.
`ovumcy_calendar_feed`, `ovumcy_oidc_stepup_continue`, `ovumcy_oidc_binder` and
`ovumcy_oidc_link_confirm` also postdate the consolidation and, unlike `ovumcy_flash_exempt`, have no
entry at all. `internal/security/field_crypto_golden_test.go` holds AAD-bound and legacy field
ciphertexts.
They pin the HKDF labels, AAD construction, envelope, and payload layout; never regenerate the
fixtures to make these tests pass.

## Transparency

The cycle-prediction algorithm is fully documented in
[docs/cycle-prediction.md](docs/cycle-prediction.md), including its assumptions,
limitations, and an explicit medical disclaimer. The worked examples in that
document are mirrored 1:1 by reference tests, so the documentation and the code
cannot silently drift apart. Anyone can read exactly how a prediction is made and
verify it against the numbers.

## Running the suite

`bash scripts/check.sh` runs every check of a pull request that a workstation can run
([CONTRIBUTING.md](CONTRIBUTING.md) lists them all). The parts on their own:

```bash
# Go: unit + integration + property + fuzz seeds.
# Scoped to the module's Go trees (not ./...) so a local node_modules/ — where a
# vendored JS dependency ships a .go file — isn't swept into the wildcard.
# -timeout 30m: Go's default is 10 minutes PER PACKAGE, and internal/api's
# DB-integration suite alone took 887-1101 s here (measured 2026-09-20; CI
# shards it into 20m cells), so the default dies as
# `panic: test timed out after 10m0s` with a goroutine dump that reads like a
# product bug. Read that panic as the budget, not a defect.
go test ./cmd/... ./internal/... ./migrations/... ./scripts/... ./web/... -timeout 30m

# Active fuzzing of a single target
go test ./internal/services/ -run '^$' -fuzz FuzzParseDayDate -fuzztime 30s

# End-to-end (Playwright)
npm run e2e

# Mutation testing (slow; local, or the weekly CI job)
bash scripts/mutation.sh baseline
```

## Checking patch coverage locally

`scripts/patchcov` is the same gate CI's `patch-coverage` job runs: every modified,
coverable Go line in your diff against `origin/main` must be exercised by a test
(a genuinely unreachable line is excluded with a trailing `// codecov:ignore`, see
the comment at the top of `scripts/patchcov/main.go`).

**Warning: running `patchcov` against a stale `coverage.out` gives a false pass.**
The gate reads whatever profile is on disk and never checks how it was produced.
A `coverage.out` left over from before your latest edit — or written by a run over
a narrower package set than the diff touches — still names your newest lines as
covered, and CI, which always starts from a clean checkout and regenerates the
profile over the whole scoped tree, fails on the same diff. This has bitten
contributors more than once — always regenerate the profile fresh, over the full
command below, before trusting a local "gate OK".

The gate judges commits. It refuses to answer (exit 2) while a Go file is not
committed, and when the commits since `BASE_REF` change no file. A change with no
Go line to measure, documents only for one, passes with "nothing to cover".

This isn't enforced by a local hook — CI's `patch-coverage` job is the gate,
run on every PR. To check before pushing, reproduce CI's coverage condition
end to end: delete the old profile and regenerate it over the whole scoped
package set. `go clean -testcache` and `-count=1` are belt and braces — an
edited file already invalidates its own cached result — but the recipe keeps
both so a partial local rerun cannot leave any of the profile stale:

```bash
rm -f coverage.out
go clean -testcache
go test ./cmd/... ./internal/... ./migrations/... ./scripts/... ./web/... \
  -timeout 30m \
  -coverprofile=coverage.out -covermode=atomic \
  -coverpkg=./cmd/...,./internal/...,./migrations/...,./scripts/...,./web/... \
  -count=1
COVERAGE_FILE=coverage.out BASE_REF=origin/main go run ./scripts/patchcov
```

## Honest limits

- Mutation efficacy will never be 100%: equivalent mutants are unkillable by
  construction, and we refuse to add brittle markup/log-string tests just to move
  a number.
- Predictions are calendar-based estimates, not medical advice or contraception
  (see the disclaimer in the cycle-prediction doc).

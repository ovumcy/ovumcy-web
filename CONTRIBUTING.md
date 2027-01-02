# Contributing to Ovumcy

Thanks for contributing.

## Development Setup

1. Install Go (the version in `go.mod` or newer) and Node.js 22 or newer. Fork the repository,
   clone it and make a branch from `main`.
2. Install the frontend packages:

```bash
npm ci
```

3. Start the app. It needs a secret key and an absolute path for its restore-fence file, in a folder
that exists; `.tmp/` is ignored by git:

```bash
mkdir -p .tmp/fence
[ -e .tmp/secret-key ] || openssl rand -hex 32 > .tmp/secret-key
export SECRET_KEY_FILE="$PWD/.tmp/secret-key"
export CALENDAR_FEED_FENCE_PATH="$PWD/.tmp/fence/calendar-feed.fence"
export COOKIE_SECURE=false   # plain HTTP on localhost
export LISTEN_ADDRESS=127.0.0.1   # this machine only; unset listens on every IPv4 interface
go run ./cmd/ovumcy
```

The first start compiles for some minutes without a word. Then open `http://127.0.0.1:8080/register`
(`PORT` changes the port). The first sign-up asks for a setup code; print it in a second terminal, in
the same folder:

```bash
SECRET_KEY_FILE="$PWD/.tmp/secret-key" go run ./cmd/ovumcy setup-code
```

The database is `data/ovumcy.db`. After a change under `web/src` or to the classes in a template, run
`npm run build`, commit what it writes to `web/static` and start the app again.
[Where to start reading](docs/architecture.md#where-to-start-reading) names the first files to open.

4. Commit, then run the checks:

```bash
bash scripts/check.sh                       # everything a workstation can run
bash scripts/check.sh changelog vet go-test # only the named checks
```

It needs bash, runs the commands CI runs and ends with three lists: what passed, what failed
and what did not run because a tool is missing, which it names with the command that builds CI's own. It
installs nothing. The Go tests come last and are by far the longest part. They include the
Postgres-backed ones, which start a container and need Docker. On Windows, run it from Git Bash.

These are the required checks. Two of them, `e2e-postgres-smoke` and `e2e-cross-browser`, pass on
a pull request without running: they do their work on `main` after the merge. Run them
yourself when a change concerns Postgres or another browser.

| Required check | What it asks | Locally |
| --- | --- | --- |
| `test` | Go and frontend tests, linters, the license inventory, the workflows' syntax | `go-test`, `vet`, `staticcheck`, `golangci`, `deadcode`, `archcheck`, `licenses`, `actionlint`, `frontend` |
| `patch-coverage` | Every changed Go line that can be covered is run by a test | part of `go-test`, once the Go files are committed |
| `changelog-fragment` | The pull request adds its changelog fragment (see below) | `changelog`, once the fragment is committed |
| `gosec` | Security patterns in Go code | `gosec` |
| `govulncheck` | Known vulnerabilities in code the binary reaches | `govulncheck` |
| `race` | The concurrent packages under Go's race detector | `go test -race <package>`, with a C compiler |
| `e2e` | The browser suite on SQLite | `npm run e2e`, after `npx playwright install chromium` |
| `e2e-postgres-smoke` | Chosen browser tests on Postgres | `npm run e2e:postgres` |
| `e2e-cross-browser` | One browser test on Chromium, Firefox and WebKit | `npm run e2e:cross-browser` |
| `gitleaks` | No secret in any commit | only in CI |
| `trivy-fs` | Known vulnerabilities in the dependency manifests | only in CI |
| `trivy-image` | Known vulnerabilities in the built image, for both platforms | only in CI |
| `Analyze (go)` | CodeQL over the Go code | only in CI |
| `Analyze (javascript-typescript)` | CodeQL over the scripts | only in CI |
| `Analyze (actions)` | CodeQL over the workflows | only in CI |

`test` also asks three things only CI answers: that the `Dockerfile` builds with the Go version of
`go.mod`, that the security requirement table agrees with its evidence register, and that the
Postgres-backed tests pass on the Postgres version of the example stacks too. A check skips itself
when a pull request changes nothing it reads.

`scripts/archcheck` reads the whole tree and answers three architecture
questions: nothing under `internal/api` or `internal/apideps` imports
persistence, the layers of [docs/architecture.md](docs/architecture.md) import
in one direction only (`internal/services` and `internal/db` never reach up into
transport, `internal/db` never reaches up into `internal/services`, and
`internal/models` depends on no other package in the module), and no schema is
migrated at runtime. It asks about the tree rather than about a diff, so it
answers the same way however the code got there — including for a file behind a
build tag your platform does not select, which a package listing would not see.
Test files are outside the two import rules on purpose: a fixture proves a
repository against the service that owns it, and the reverse. CI runs it too.

The same check refuses a commit, through `.githooks/pre-commit`. That file is
tracked but git hooks are not, so it has to be installed once per clone:

```bash
printf '#!/bin/sh\nexec sh "$(git rev-parse --show-toplevel)/.githooks/pre-commit" "$@"\n' > .git/hooks/pre-commit
chmod +x .git/hooks/pre-commit
```

A shim rather than a copy, so a later change to the tracked check is picked up
without reinstalling.

Skipping the install costs nothing but the early warning — CI is the backstop.

If your change touches Go code, it must also pass patch coverage: every
modified, coverable Go line needs to be exercised by a test. `go-test` above asks
that too, against a fresh profile and `origin/main` (`BASE_REF` names another
base, such as `upstream/main` in a fork). See "Checking patch coverage locally"
in [TESTING.md](TESTING.md) before you run `scripts/patchcov` by hand: a stale `coverage.out` gives a false pass.

## Reporting Bugs

Before opening a bug, check existing issues:
- https://github.com/ovumcy/ovumcy-web/issues

When opening a bug report, include:
- environment (OS, browser, Go/Node versions),
- exact steps to reproduce,
- expected vs actual behavior,
- relevant logs/screenshots,
- commit hash or branch if testing unreleased code.

Use the bug report template in `.github/ISSUE_TEMPLATE/bug_report.yml`.

Security issues should not be reported publicly. Use [SECURITY.md](SECURITY.md).

## Pull Request Rules

- Open the pull request against `main`. Its text says what changed, why, and how you checked it.
- Add one changelog fragment, `changelog.d/<slug>.md` ([Changelog Fragments](#changelog-fragments)).
- Keep changes scoped and atomic.
- Add/adjust tests for behavioral changes.
- `internal/i18n/locales/en.json` is the canonical source for UI strings. When you add or rename strings, mirror the change in `ru.json`, `es.json`, `fr.json`, `de.json`, `it.json`, `da.json`, and `ms.json` (the eight locales advertised as supported in the README). If you cannot provide a native translation for a non-`en` locale, copy the English string verbatim and list the copied keys and their locales in the pull request description. The gap cannot be marked in the file itself: the locale files are strict JSON parsed at boot, so a comment breaks startup, an extra key fails `TestLocaleKeysParity`, and a marker inside the value is no longer the verbatim English string.
- Do not introduce legacy compatibility paths unless explicitly required.

## Translation Style

A catalogue value is copy, not a gloss. Translate the intent and keep the tone of the English, then
read the sentence back in the target language as if it had been written there first: word-for-word
renderings of English order and idiom read as machine output even when every word is correct.

- Write the target language's own sentence shape. Malay, for example, puts the qualifier after the
  noun (`simptom tersuai`, not `tersuai simptom`), drops the copula where English needs one, and
  uses plain imperatives (`Pilih tarikh`) rather than padded requests.
- Keep one term per concept across the whole catalogue and the Go-side copy (`anggaran` for
  *estimate*, `ramalan` for *prediction*, `tempoh subur` for *fertile window*, `haid` for *period*).
  A second synonym for the same concept is the most common way a translation starts to look
  generated.
- Address the reader as one person, without a gendered or honorific form, and never with the
  English `you` visible as a calque.
- Carry the medical-safety framing into every prediction surface: an estimate word in the target
  language, in the same places the English has one. Sanitised copy is a defect, not a style choice.
- Do not inflect a counted noun for plurality unless the language requires it. Malay has a single
  CLDR plural category, so its plural families carry `key.other` only and no dead `key.one`.
- Placeholders (`%s`, `%d`) are contracts: keep every one, keep its type, and reorder them only
  when the target sentence genuinely reads better.

## Migrations

`migrations/` holds the SQLite files and `migrations/postgres/` the Postgres ones. Migration files
are immutable once released: fix forward with a new migration, never edit an applied one. The prose inside a migration is a snapshot of the contract at the time it shipped and
is not updated afterwards — the current contract always lives in the docs. Two known historical
spots, kept as shipped:

- `032_calendar_feed_verifier_mac.sql` (both dialects) describes how legacy feed rows behaved
  before the key-rotation sentinel existed; the current rotation contract is documented in
  [docs/security/cryptography.md](docs/security/cryptography.md) and
  [docs/self-hosted.md](docs/self-hosted.md).
- `003_daily_logs_schema_reconcile.sql` and `024_daily_logs_bbt_nullable.sql` end with
  `INSERT OR REPLACE INTO sqlite_sequence(…)`. `sqlite_sequence` has no unique index, so the
  statement appends a duplicate row instead of replacing one. The value it writes matches what
  SQLite already maintains through the preceding `INSERT … SELECT`, so the extra row is inert —
  do not copy the pattern into a new migration.

## API Stability Contract

`internal/api/routes.go` is the source of truth for HTTP endpoints; [docs/openapi.yaml](docs/openapi.yaml) is the authoritative description of the JSON surface.

`/api/v1/*` is the only HTTP API prefix, and external wrappers and integrations should
target it exclusively. There is no `/api/v2/*` and none is planned: a breaking change
ships in a new major release of Ovumcy on the same `/api/v1/*` prefix, never under a
parallel one. Endpoints content-negotiate, so the JSON shape is part of the contract:

- Non-breaking, any minor or patch release: a new response field, a new optional
  request field, a new endpoint. A published response schema that lists its fields
  exactly (`additionalProperties: false`) fails a strict validator on a new field,
  so a client that validates responses strictly must validate against the spec of
  the release it runs.
- Breaking, major release only: renaming or removing a field, requiring a request
  member that was optional, refusing one that was accepted, changing what a field or
  an operation means, changing a status code, a route or an error key. Each ships as
  a **Breaking (API shape)** entry in CHANGELOG.md that names what a client has to
  change (the marker is described under Changelog Fragments below).
- A new per-account rate limit is not a break: it answers `429` only to a client that
  was already guessing a credential or a code, and is recorded as an ordinary
  Security or Added entry.
- A correction that makes docs/openapi.yaml describe what the server already does is
  not a breaking change, even when the corrected text is stricter than the old one;
  it is listed under **Fixed**.
- `info.version` in docs/openapi.yaml names the major release the contract belongs
  to — `3.0.0` for every v3.x release — and changes only with a major release.
- The export payload (`GET /api/v1/exports/{json,csv,summary,cycles}`) follows the separate
  stability contract in [docs/export.md](docs/export.md).

v3.0.0 is the current major release. It changes `/api/v1/*` in place; the largest changes:
two-factor changes and a new recovery code require a `code` while two-factor sign-in is on,
sign-up answers `403` once an account exists unless `REGISTRATION_MODE=open`, a forced
password reset passes the second factor first, and request bodies are capped at 256 KiB
outside the JSON restore. **Breaking Changes** in the v3.0.0 section of CHANGELOG.md is the
complete list; the v2.0.0 section holds the breaks of the first major release under this
policy.

If you script against `/api/v1/*` from outside the bundled UI, pin a specific image
tag and re-validate on every upgrade: minor and patch releases within a major are
safe; before a major upgrade, read its **Breaking (API shape)** entries. v3.1.0 broke
this rule: it is a minor release with two such entries, so read them before you move to
it from v3.0.x. Releases after it are held to the rule by a check.

## Changelog Fragments

Every pull request adds one changelog fragment, `changelog.d/<slug>.md` — the slug is the branch name
without its type prefix, so `fix/cli-schema-check` adds `changelog.d/cli-schema-check.md`
— instead of editing [CHANGELOG.md](CHANGELOG.md); Dependabot's pull requests are the one exception,
described below. The check refuses a pull request none of whose added fragments carries that name.
Several pull requests inserting an entry at the same anchor in the `[Unreleased]` section was this
repository's only recurring merge conflict, and rebasing replays the earlier commit straight back
into the contested spot; a file per branch has no shared anchor.

A fragment holds exactly the text that used to go under `[Unreleased]` — a Keep a Changelog section
header plus the entry:

```markdown
### Fixed

- **Short summary.** What changed, and what an operator or a user notices.
```

- Valid headers are `### Breaking Changes` (since 3.0.0), the Keep a Changelog sections — `### Added`,
  `### Changed`, `### Deprecated`, `### Removed`, `### Fixed`, `### Security` — and the two this
  changelog has always carried after them, `### Internal` and `### Dependencies`. Several sections may
  appear in one fragment; assembly puts them in that order, so a major release's notes open with
  their breaking changes.
- An entry for a breaking `/api/v1/*` change (as the API Stability Contract above defines it) stays
  in its ordinary section — usually `### Changed` or `### Fixed` — and opens its bold summary with
  `Breaking (API shape):`, for example
  `- **Breaking (API shape): onboarding step 2 no longer accepts age_group.**`. The entry names what
  a client has to change. Before a major release, one fragment under `### Breaking Changes` lists
  every such entry in a line each, with what operators must do before upgrading. A break is judged
  against the last release, so a route, or a behaviour introduced and changed again between two
  releases, that no release shipped carries no marker.
- Every other break an operator has to act on, such as a changed default or a setting that is now
  required, carries the same marker with its own kind: `Breaking (configuration):`. Any entry
  marked `Breaking`, and any entry under `### Breaking Changes`, needs a release that raises the
  major number: `assemble` refuses a lower version and writes nothing, and the `changelog-fragment`
  check refuses such a section in `CHANGELOG.md` for every release after 3.1.0.
- A pull request with no user-visible change adds a fragment whose first line is exactly `none`;
  anything below that line is ignored, so the reason can be written underneath it.
- `CHANGELOG.md` itself is edited directly only by release assembly and by corrections to text that
  has already been released. At release time,
  `go run ./scripts/changelogd assemble -version X.Y.Z` merges the accumulated fragments (and
  anything still frozen under `[Unreleased]`) into a new released section in Keep a Changelog order
  and deletes the consumed fragments.
- The `changelog-fragment` CI check enforces this: it fails a pull request that adds neither a valid
  fragment nor the heading of a new release (`## [x.y.z]`) in `CHANGELOG.md`, and it names the file
  and the problem when a fragment (added or modified) has an unknown section header or no entry
  text. It also fails a pull request that edits `CHANGELOG.md` above the first released
  `## [x.y.z]` heading — the title or the `[Unreleased]` body — unless it adds a new release
  heading (assembly), whether or not a fragment is added beside it. Re-typing an existing heading,
  such as a date correction, is not assembly: that heading belongs to its released section, so
  correcting it is allowed, and it never licenses an edit above it.
- A pull request adds exactly one fragment: a second added fragment is refused, and so is deleting
  or renaming away a fragment another branch landed, unless that fragment's content is `none`
  (it holds no entry). A `none` fragment renamed into a real entry stays refused. To check the
  naming rule locally against the branch name a pull request will carry — on a detached worktree,
  or under another branch name — set `GITHUB_HEAD_REF` (the variable CI provides); it overrides
  the current branch.
- Dependency updates opened by Dependabot are exempt: the check stays required for them but returns
  success without a fragment, since the bot cannot write one. Nothing collects their entries
  automatically either: at release time the `### Dependencies` section is compiled from
  `git log <last-tag>..HEAD` over the Dependabot merges and entered as one fragment before
  `assemble` runs — a step of the release checklist, not of the gate.

## Releasing

For maintainers; a contribution needs none of this.

- Every release-tag mention in README.md (intro blurb, Docker quick start image tag,
  cosign/attestation/SBOM verification examples, Releases section) moves to the new tag in the
  post-tag follow-up below, together with the pins. `go test ./scripts/readmeversion/...` fails if
  any occurrence disagrees with the others or with the root compose fallback.
- After the release's Docker Image workflow has published and signed the image (its digest does not
  exist before), run `go run ./scripts/imagepin -version vX.Y.Z` in a follow-up pull request: it
  rewrites every compose fallback, example `.env` pin and README image reference to
  `vX.Y.Z@sha256:<digest>`, and `scripts/readmeversion` refuses a bare tag or a digest that
  differs from the root `docker-compose.yml`. The guard only checks that the pins agree, so verify
  the digest first (`gh attestation verify oci://ghcr.io/ovumcy/ovumcy-web@<digest>` against the
  tag's ref and commit, as in README's "Verify the image") and pass it with `-digest`.
- Post-tag checklist, before that follow-up merges and before `latest` is promoted: resolve the
  tag's index digest, run README's "Verify the image" checks against it (`cosign verify` bound to
  `refs/tags/vX.Y.Z` and the tag's commit, then `gh attestation verify`), and record the digest and
  both results in the follow-up's body. The same pull request bumps README's release-tag mentions to
  the new tag, since `scripts/readmeversion` holds them to the pinned compose fallbacks; the release
  commit itself keeps the previous release's pins, so main never names an image that does not exist.
- Release order: the tag's run publishes and signs `vX.Y.Z` only and never moves `latest`; then the
  operator runs the post-tag checks above; only after both pass, dispatch
  `gh workflow run promote-latest.yml --ref main -f tag=vX.Y.Z`, which re-verifies the release
  bound to the tag and its commit and moves `latest` on both registries. Promote the same day: until
  then the daily signature-drift check is red on `latest`.

## Commit Style

Use imperative commit messages, e.g.:

- `Fix calendar ovulation tag precedence`
- `Pin staticcheck version in CI`

Most of the history puts a `type(scope):` prefix in front, such as `fix(calendar):`. No check asks
for it.

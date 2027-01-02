<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/screenshots/ovumcy-logo-horizontal-dark.svg">
    <img src="docs/screenshots/ovumcy-logo-horizontal.svg" alt="Ovumcy" width="640">
  </picture>
</p>

<p align="center">
  <strong>A menstrual cycle tracker you run yourself. Your data stays on your server.</strong>
</p>

<p align="center">
  <!-- The CI badge reads the MERGE-QUEUE run, not the push that follows it: `main` is
       written only through the queue, so that run is the last attempt to enter the branch
       and it tests the exact commit that lands. The unfiltered badge read the push run,
       where any cancellation renders as failing — a job that hits `timeout-minutes` is
       reported `cancelled`, which took the badge red on 2026-08-17 with no failed job in
       the run. Do not add `branch=main`: queue runs live on `gh-readonly-queue/...`, and
       that pair returns "no status". -->
  <a href="https://github.com/ovumcy/ovumcy-web/actions/workflows/ci.yml?query=event%3Amerge_group"><img src="https://github.com/ovumcy/ovumcy-web/actions/workflows/ci.yml/badge.svg?event=merge_group" alt="CI"></a>
  <a href="https://github.com/ovumcy/ovumcy-web/actions/workflows/codeql.yml"><img src="https://github.com/ovumcy/ovumcy-web/actions/workflows/codeql.yml/badge.svg" alt="CodeQL"></a>
  <a href="https://securityscorecards.dev/viewer/?uri=github.com/ovumcy/ovumcy-web"><img src="https://api.securityscorecards.dev/projects/github.com/ovumcy/ovumcy-web/badge" alt="OpenSSF Scorecard"></a>
  <a href="https://www.bestpractices.dev/projects/13130"><img src="https://www.bestpractices.dev/projects/13130/badge" alt="OpenSSF Best Practices"></a>
  <a href="https://app.codecov.io/gh/ovumcy/ovumcy-web"><img src="https://codecov.io/gh/ovumcy/ovumcy-web/graph/badge.svg" alt="Coverage"></a>
</p>

<p align="center">
  <a href="https://github.com/ovumcy/ovumcy-web/releases"><img src="https://img.shields.io/github/v/release/ovumcy/ovumcy-web?display_name=tag" alt="Release"></a>
  <a href="https://go.dev/"><img src="https://img.shields.io/badge/Go-1.27.5+-00ADD8?logo=go" alt="Go Version"></a>
  <a href="https://www.gnu.org/licenses/agpl-3.0"><img src="https://img.shields.io/badge/License-AGPL%20v3-blue.svg" alt="License: AGPL v3"></a>
  <a href="https://github.com/ovumcy/ovumcy-web/pkgs/container/ovumcy-web"><img src="https://img.shields.io/endpoint?url=https%3A%2F%2Fraw.githubusercontent.com%2Fovumcy%2Fovumcy-web%2Fbadges%2Fpulls.json&logo=docker" alt="GHCR pulls"></a>
  <a href="https://hub.docker.com/r/ovumcy/ovumcy-web"><img src="https://img.shields.io/docker/pulls/ovumcy/ovumcy-web" alt="Docker Hub pulls"></a>
  <a href="https://mastodon.social/@ovumcy"><img src="https://img.shields.io/badge/Mastodon-@ovumcy-6364FF?logo=mastodon&logoColor=white" alt="Mastodon: @ovumcy"></a>
</p>

<p align="center">
  <a href="https://install-app.yunohost.org/?app=ovumcy"><img src="https://install-app.yunohost.org/install-with-yunohost.svg" alt="Install with YunoHost" height="20"></a>
  <a href="https://apps.truenas.com/catalog/ovumcy_community/"><img src="https://img.shields.io/badge/TrueNAS-community%20app-0095D5?logo=truenas&logoColor=white" alt="TrueNAS community app"></a>
  <a href="https://github.com/Start9-Community/ovumcy-startos"><img src="https://img.shields.io/badge/StartOS-community%20package-2E3440" alt="StartOS community package"></a>
</p>

<p align="center">
  <a href="#quick-start">Quick Start</a> ·
  <a href="#features">Features</a> ·
  <a href="#demo-and-screenshots">Screenshots</a> ·
  <a href="docs/self-hosted.md">Self-hosting guide</a> ·
  <a href="https://ovumcy.com">ovumcy.com</a>
</p>

Ovumcy is a menstrual cycle tracker you run on your own server. If the thought of your period dates, symptoms, and fertile-window estimates sitting on someone else's cloud makes you uneasy, this is for you: quick daily logging, cycle insights that are actually useful, and health data that stays on a machine you control.

- **One service.** A single Go binary or container with a server-rendered web UI, installable on a phone home screen.
- **Your storage.** SQLite out of the box; PostgreSQL when you want it.
- **No strings.** No vendor account, no analytics, no telemetry. CSV and JSON export whenever you like.

> ⭐ **If Ovumcy is useful to you, star the repository.** Ovumcy is under active development, and stars are how people looking for a private cycle tracker find it. More ways to help: [Support the Project](#support-the-project).

This README describes the current `main` branch. The latest tagged release is `v3.1.0`.

## Contents

- [Quick Start](#quick-start) · [Configuration](#configuration)
- [Demo and Screenshots](#demo-and-screenshots)
- [Why Ovumcy](#why-ovumcy) · [Features](#features) · [How Predictions Work](#how-predictions-work)
- [Reminders & Notifications](#reminders--notifications) · [Supported Languages](#supported-languages)
- [Privacy and Security](#privacy-and-security) · [Official Domains](#official-domains) · [Short FAQ](#short-faq)
- [Architecture](#architecture) · [Operator CLI](#operator-cli) · [Related Projects](#related-projects)
- [Development](#development) · [Contributing](#contributing) · [Support the Project](#support-the-project)
- [Releases](#releases) · [License](#license)

## Quick Start

### Docker

On a Linux host with Docker:

```bash
mkdir -p ovumcy && cd ovumcy
curl -fsSL -o docker-compose.yml https://raw.githubusercontent.com/ovumcy/ovumcy-web/main/docker-compose.yml
curl -fsSL -o .env https://raw.githubusercontent.com/ovumcy/ovumcy-web/main/.env.example
mkdir -p -m 700 secrets
[ -e secrets/ovumcy_secret_key ] || (umask 077 && openssl rand -hex 32 > secrets/ovumcy_secret_key)
sudo chown 10001:10001 secrets/ovumcy_secret_key   # the image's user must be able to read it
docker compose up -d
```

The compose file reads the app secret from `./secrets/ovumcy_secret_key` (`SECRET_KEY_FILE`), so it never shows in `docker inspect`, and refuses to start until that file exists. To pass `SECRET_KEY` in `.env` instead, delete the `secrets:` blocks from the compose file. An existing instance upgrading from `SECRET_KEY` in `.env` puts its current key in the file, never a new one: see [Self-hosted guide](docs/self-hosted.md#reverse-proxy-examples).

Then open `http://127.0.0.1:8080` and create the first account. After two short setup questions you are on the Today page, where an entry saves itself.

The release installed here, v3.1.0, asks for no setup code. Later releases do, so that only somebody who runs the server can open its first account; there this command prints it:

```bash
docker compose exec ovumcy /app/ovumcy setup-code
```

Do not run it on v3.1.0: that release does not know the command and would start a second server in the container.

The compose file pulls the latest tagged release, `ghcr.io/ovumcy/ovumcy-web:v3.1.0@sha256:676650573a8a3eedb198510248c58fe985e8ad73d5d7af8ac7f6ccd11169f13f`, from GHCR; no GitHub login is needed.

- **The digest fixes the bytes.** `pull_policy: always` re-checks the registry on every restart, but a moved tag cannot change what runs. To move to a new release, take its new pin from the compose file or README on `main`, or look its digest up yourself. A release's own tagged files name the release before it, or a bare tag: they cannot carry its digest, because the image is built from them.
- **Names.** The same image is mirrored to Docker Hub as `docker.io/ovumcy/ovumcy-web` under the same tags and at the same digest. Tagged releases from `v0.7.1` onward publish under these names.
- **Moving tags.** `:latest` names the newest stable release (a pre-release tag never moves it). `:main` is built from the tip of `main` and signed the same way, but it is not a release. For anything you rely on, pin a release at its digest.

To run a different release, set `OVUMCY_IMAGE` in `.env` or on the command line, as `tag@digest` (a bare tag runs whatever the tag points at when pulled; [Verify the image](#verify-the-image) shows how to look up and check a release's digest):

```bash
OVUMCY_IMAGE=ghcr.io/ovumcy/ovumcy-web:v3.1.0@sha256:676650573a8a3eedb198510248c58fe985e8ad73d5d7af8ac7f6ccd11169f13f docker compose up -d
```

The base compose file binds to loopback. For a deliberate LAN or private-network bind, set `HOST_BIND_ADDRESS` in `.env` to a specific private IP you control; only compose reads it. Inside the container the server listens on `PORT` on every IPv4 interface, which the port publish needs, so leave `LISTEN_ADDRESS` unset under compose.

For production-style setups:

- put Ovumcy behind a reverse proxy with the examples in [docs/self-hosted.md](docs/self-hosted.md) instead of exposing `8080` directly;
- for Postgres, start from [docs/examples/postgres/docker-compose.yml](docs/examples/postgres/docker-compose.yml) and [docs/examples/postgres/.env.example](docs/examples/postgres/.env.example);
- choose one storage engine per deployment: there is no SQLite-to-Postgres migration tool yet.

> **Upgrading to v3.1.0?** Back up the database **and** its `SECRET_KEY` with the server stopped, then read [Upgrading to 3.1.0](docs/self-hosted.md#upgrading-to-310) before the first start. The change most likely to stop you:
> - **`COOKIE_SECURE` is on when it is unset.** On a server opened over plain `http://` nobody can sign in until you set `COOKIE_SECURE=false`. If `PUBLIC_BASE_URL` starts with `http://`, the server refuses to start and names both settings.
>
> From a release older than v3.0.0, read the next box as well.

> **Upgrading to v3.0.0?** Back up the database **and** its `SECRET_KEY` with the server stopped, then read these before the first start (operator detail: [Upgrading to 3.0.0](docs/self-hosted.md#upgrading-to-300)):
> - **API clients:** `/api/v1/*` changes in place: **Breaking Changes** in [CHANGELOG.md](CHANGELOG.md), contract in [docs/openapi.yaml](docs/openapi.yaml).
> - **Sign-up closes after the first account** unless `REGISTRATION_MODE=open` is set; `OIDC_AUTO_PROVISION=true` refuses to start without it.
> - **SSO accepts only an ID token issued to Ovumcy alone:** use a dedicated client; ZITADEL needs `OIDC_ALLOWED_EXTRA_AUDIENCES` ([docs/oidc.md](docs/oidc.md)).
> - **The first start rebinds field-encrypted values:** [Upgrading from v2.5.x](docs/self-hosted.md#upgrading-from-v25x-field-encryption-is-rebound-on-start).
> - **Going back to v2.5.0** means restoring the pre-upgrade backup and re-revoking every account by hand: [Downgrading from v3.0.0 to v2.5.0](docs/self-hosted.md#downgrading-from-v300-to-v250).
>
> Then follow the [Safe Upgrade Procedure](docs/self-hosted.md#safe-upgrade-procedure). Coming from a release before v2.5.0: [docs/upgrade-history.md](docs/upgrade-history.md) as well.

Running the image with plain `docker run` (Portainer, Watchtower and Kubernetes take the same two mounts) instead of compose? Give it the fence volume as well as the data volume, and **never recreate the container without the fence volume**:

```bash
mkdir -p -m 700 secrets
[ -e secrets/ovumcy_secret_key ] || (umask 077 && openssl rand -hex 32 > secrets/ovumcy_secret_key)
sudo chown 10001:10001 secrets/ovumcy_secret_key   # the image runs as uid 10001
docker run -d --name ovumcy --read-only --tmpfs /tmp \
  --cap-drop ALL --security-opt no-new-privileges \
  -p 127.0.0.1:8080:8080 \
  -e SECRET_KEY_FILE=/run/secrets/ovumcy_secret_key \
  -e COOKIE_SECURE=false \
  -v "$PWD/secrets/ovumcy_secret_key:/run/secrets/ovumcy_secret_key:ro" \
  -v ovumcy_fence:/app/fence -v ovumcy_data:/app/data \
  ghcr.io/ovumcy/ovumcy-web:v3.1.0@sha256:676650573a8a3eedb198510248c58fe985e8ad73d5d7af8ac7f6ccd11169f13f
```

The sign-up page of a release after v3.1.0 asks for the code that `docker exec ovumcy /app/ovumcy setup-code` prints.

In Git Bash on Windows with Docker Desktop, leave out the `chown` line, put `MSYS_NO_PATHCONV=1` before `docker run` and write `$(pwd -W)` for `$PWD`; otherwise Docker refuses the mount.

`COOKIE_SECURE=false` is for opening the app over plain HTTP, as here; behind HTTPS pass `COOKIE_SECURE=true` instead. Back up `secrets/ovumcy_secret_key` with your other secrets and keep it: a recreated container needs the same key, and a key passed with `-e SECRET_KEY=…` instead shows in clear text in `docker inspect`. Without a volume at `/app/fence` the fence would sit on the container's writable layer, which every recreation throws away, and the next start would read the database as a restored backup: sign every owner out, revoke every local password and recovery code, delete every OIDC identity link, clear every TOTP enrollment and webhook endpoint, and disarm every calendar feed. The image refuses that start instead, naming `CALENDAR_FEED_FENCE_PATH` — see [Calendar Feed Restore Fence](docs/self-hosted.md#calendar-feed-restore-fence). The same revocation runs once on the first start that mounts a fence on a database that had run with `CALENDAR_FEED_FENCE_OPTOUT`, so record each account's OIDC `(issuer, subject)` pair from your identity provider before that start.

<a id="verify-the-image" name="verify-the-image"></a>
<details>
<summary><strong>Verify the image before running it (recommended)</strong></summary>

Every published image is Cosign-signed (keyless, via GitHub Actions OIDC — no long-lived signing key), carries a SLSA build-provenance attestation, and ships an SBOM attached at build time. Releases after v2.5.0 also sign that SBOM as a separate per-platform attestation; v2.5.0 and earlier carry only the in-index BuildKit SBOM, covered by the index signature. Verifying a tagged release needs [`cosign`](https://docs.sigstore.dev/cosign/system_config/installation/), the [`gh`](https://cli.github.com/) CLI signed in to any GitHub account, `git` and `docker`. The checks bind the image to the [`v3.1.0` tag](https://github.com/ovumcy/ovumcy-web/releases/tag/v3.1.0) and to the commit it names, not merely to this repository, so an image this workflow signed for another release or for `main` fails them:

```bash
TAG=v3.1.0
# The commit the tag names, read from the source repository rather than from the registry
SHA=$(git ls-remote https://github.com/ovumcy/ovumcy-web "refs/tags/$TAG^{}" | cut -f1)
# The digest the tag resolves to now; every check below reads this digest, not the tag
DIGEST=$(docker buildx imagetools inspect ghcr.io/ovumcy/ovumcy-web:$TAG --format '{{ .Manifest.Digest }}')

# 1. Cosign signature: this workflow, run for this tag at this commit
cosign verify "ghcr.io/ovumcy/ovumcy-web@${DIGEST:?}" \
  --certificate-identity "https://github.com/ovumcy/ovumcy-web/.github/workflows/docker-image.yml@refs/tags/$TAG" \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com \
  --certificate-github-workflow-ref "refs/tags/$TAG" \
  --certificate-github-workflow-sha "${SHA:?}"

# 2. SLSA build provenance: built by this workflow from this tag at this commit
gh attestation verify "oci://ghcr.io/ovumcy/ovumcy-web@${DIGEST:?}" --repo ovumcy/ovumcy-web \
  --signer-workflow ovumcy/ovumcy-web/.github/workflows/docker-image.yml \
  --source-ref "refs/tags/$TAG" --source-digest "${SHA:?}"

# 3. SBOM (releases after v2.5.0 only; v2.5.0 and earlier carry no SBOM attestation):
#    the build's SPDX document, signed by this workflow for the platform you run
#    (the manifest of that platform, not the index; swap linux/amd64 for linux/arm64 if needed)
PLATFORM_REF=$(docker buildx imagetools inspect "ghcr.io/ovumcy/ovumcy-web@${DIGEST:?}" \
  | awk '/^ *Name:/{n=$2} /Platform: +linux\/amd64$/{print n}')
cosign verify-attestation --type spdxjson "${PLATFORM_REF:?}" \
  --certificate-identity "https://github.com/ovumcy/ovumcy-web/.github/workflows/docker-image.yml@refs/tags/$TAG" \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com \
  --certificate-github-workflow-ref "refs/tags/$TAG" \
  --certificate-github-workflow-sha "${SHA:?}"

# The same document, unsigned, as stored inside the image index
docker buildx imagetools inspect "ghcr.io/ovumcy/ovumcy-web@${DIGEST:?}" --format '{{ json .SBOM }}'
```

`${SHA:?}`, `${DIGEST:?}` and `${PLATFORM_REF:?}` stop a command whose lookup came back empty. They are load-bearing: cosign and `gh` read an empty commit as no constraint at all, and the check passes without it. The SBOM attestation is bound to each platform's own manifest digest and printed as a signed in-toto statement; its base64 payload is the in-toto statement whose predicate is the SPDX document. The attestation is published on GHCR; it is not guaranteed on Docker Hub (`promote-latest`'s recursive copy may carry it), so verify check 3 on the GHCR name with the same platform digest (the mirror copies the index byte for byte, so the digests are equal).

The Docker Hub mirror answers to checks 1 and 2: substitute `docker.io/ovumcy/ovumcy-web` for the GHCR name, in the digest lookup too. The mirror is a copy of the signed manifest, not a second build; it is signed on Docker Hub itself by the same workflow identity over the same digest, and the release workflow refuses to report the mirror published until that signature verifies on Docker Hub. Details: [SECURITY.md](SECURITY.md#verifying-release-authenticity).

<a id="rebuild-the-image" name="rebuild-the-image"></a>
**Rebuild the image and compare.** The Go binary in the image is bit-for-bit reproducible, and from the first release after this was added the image around it is too: the publish workflow builds with `SOURCE_DATE_EPOCH` set to the commit's time and `rewrite-timestamp=true`, so no layer file, history entry or `created` label carries the wall clock of the build. The claim is exact and narrow: the **image manifest of one platform** (config, layers, timestamps) has the same digest on every build of one commit **with the same labels**, on one BuildKit version. The labels are part of the image config and the publisher sets some that the commit does not decide (`org.opencontainers.image.version` is `main` on the push to `main` and the version on the tag), so the script reads them from the published image and replays them. It is **not** a claim about the multi-platform index digest that a tag and the compose pin name, because the index also lists the SBOM and provenance attestation manifests, which record the build's invocation. Rebuild one platform and compare it with the published one:

```bash
git clone https://github.com/ovumcy/ovumcy-web && cd ovumcy-web && git checkout "${SHA:?}"
# Builds twice from nothing with the published image's labels, then compares with that
# platform's manifest digest in the published index; nothing is pushed anywhere
bash scripts/ci/reproducible-image.sh linux/amd64 "ghcr.io/ovumcy/ovumcy-web@${DIGEST:?}"
```

The script exits 0 and prints `matches the published linux/amd64 image manifest` when your BuildKit compresses layers the way the publisher's did; a different digest on a different BuildKit version is not by itself a sign of tampering, and the pull-request check in `.github/workflows/reproducible-image.yml` only proves two builds on one toolchain agree. The signature and provenance checks above remain the verification; this is an additional way to audit them.

**For how long.** The whole image can be rebuilt only while Alpine still serves the two package revisions that the commit's `Dockerfile` pins (`tzdata` and `ca-certificates`). Alpine keeps the current revision alone: the pins set on 2026-10-03 lasted 28 days and the next ones 8. After that the build stops at `apk add` with a "no such package" error, which says nothing about the published image. Its Go binary can still be rebuilt, because the builder stage installs no Alpine package: it needs the builder image, which the `Dockerfile` names by digest, and the Go modules, which `go.sum` names by checksum. In the checkout from above:

```bash
PLATFORM=linux/amd64
docker buildx build --platform "$PLATFORM" --target builder --build-arg BUILD_REVISION="${SHA:?}" --load -t ovumcy-rebuild .
REBUILT=$(docker create --platform "$PLATFORM" ovumcy-rebuild)
PUBLISHED=$(docker create --platform "$PLATFORM" "ghcr.io/ovumcy/ovumcy-web@${DIGEST:?}")
docker cp "$REBUILT:/out/ovumcy" ../ovumcy-rebuilt
docker cp "$PUBLISHED:/app/ovumcy" ../ovumcy-published
docker rm "$REBUILT" "$PUBLISHED"
cmp ../ovumcy-rebuilt ../ovumcy-published && echo "the binary is this commit's"
```

What this leaves out are the files from Alpine: the certificate bundle, the time zone data, the user and group lists, `os-release` and the two package records. For those an old image has its signature and provenance and, in releases after v2.5.0, the package versions in its SBOM. Releases before v2.0.0 pin no package revision, so of those only the binary can be compared.

The `v3.1.0` tag is mutable, which is why the shipped compose files and example `.env` templates name it together with its digest: `pull_policy: always` re-pulls on every restart, and only the digest keeps those restarts on the bytes you checked. If you set `OVUMCY_IMAGE` yourself, pin the digest you just checked rather than the bare tag:

```bash
# Prints the line to put in .env
echo "OVUMCY_IMAGE=ghcr.io/ovumcy/ovumcy-web@${DIGEST:?}"
```

**An untagged, unsigned digest can exist in the GHCR package, and it is safe to ignore.** The release workflow pushes the image by digest, scans every platform, and only then signs and tags it. When the scan refuses, or a step between the push and the signature fails, that digest stays in the public package: no tag, no signature, still pullable by digest, and printed in the failed run's log. Nothing you are told to run resolves to it — every command above starts from a tag, every tag the workflow writes points at a signed digest, and the Cosign check in step 1 fails on a digest that was never signed. It is kept rather than deleted on purpose: deleting it would need delete rights over the whole package inside the publish job — a `delete:packages` token, or the Admin role for this repository's `GITHUB_TOKEN` on the package — and either would let a compromised publish step delete signed releases too, a larger risk than an unsigned digest that verification already refuses.

</details>

### Prebuilt binary

Each new GitHub Release carries static Linux binaries for `amd64` and `arm64` (`ovumcy_<tag>_linux_<arch>.tar.gz`), a `SHA256SUMS` file and a build provenance attestation; releases published before these were added have none. The binary is self-contained: templates, assets, translations, migrations and time zone data are built in, so the host needs neither Go nor Node.js, only a CA certificate bundle for outbound HTTPS (OIDC sign-in, webhooks). Verify the archive before you run it:

```bash
TAG=v3.1.0
# The commit the tag names, read from the source repository rather than from the release
SHA=$(git ls-remote https://github.com/ovumcy/ovumcy-web "refs/tags/$TAG^{}" | cut -f1)

sha256sum --check --ignore-missing SHA256SUMS
# Build provenance: built by this workflow from this tag at this commit
gh attestation verify "ovumcy_${TAG}_linux_amd64.tar.gz" --repo ovumcy/ovumcy-web \
  --signer-workflow ovumcy/ovumcy-web/.github/workflows/release-binaries.yml \
  --source-ref "refs/tags/$TAG" --source-digest "${SHA:?}"
# Release attestation: GitHub's own record that this archive belongs to this published release
gh release verify-asset "$TAG" "ovumcy_${TAG}_linux_amd64.tar.gz" --repo ovumcy/ovumcy-web
tar -xzf "ovumcy_${TAG}_linux_amd64.tar.gz"
```

`${SHA:?}` stops a command whose lookup came back empty: `gh` reads an empty commit as no constraint at all. The provenance certificate of a release binary records the tag and the tagged commit, so an archive attested for another tag, another commit or `main` fails the second command. Releases v2.5.0 and earlier carry a certificate that records `refs/heads/main` instead: for those, run the same `gh attestation verify` without `--source-ref` and `--source-digest`, which checks the signer workflow only; `gh release verify-asset` still ties each of their archives to its release by digest.

Then start it with a secret, a database path and a restore fence path. The fence directory must be on persistent storage and outside whatever your database backups capture; it must already exist, and the fence path must be absolute (the server refuses a relative one): see [Calendar Feed Restore Fence](docs/self-hosted.md#calendar-feed-restore-fence). Without `CALENDAR_FEED_FENCE_PATH` the server refuses to start.

```bash
export SECRET_KEY_FILE=/etc/ovumcy/secret-key
export DB_PATH=/var/lib/ovumcy/ovumcy.db
export CALENDAR_FEED_FENCE_PATH=/var/lib/ovumcy-fence/calendar-feed.fence
export LISTEN_ADDRESS=127.0.0.1
export COOKIE_SECURE=false   # plain HTTP on this machine; set true behind HTTPS
./ovumcy_<tag>_linux_amd64/ovumcy
```

Keep `LISTEN_ADDRESS` set: unset, the binary listens on every IPv4 interface over plain HTTP, and on a fresh database the first sign-up, which becomes the instance's owner account, is open to anyone who reaches it. Expose it through an HTTPS reverse proxy on the same host instead.

Run it as an unprivileged user that owns both directories. Leave `CALENDAR_FEED_FENCE_REQUIRE_MOUNT` unset unless the fence directory is a mount of its own: the container image sets it, and it refuses a fence directory on the root filesystem or in memory (`tmpfs`, such as `/run` or `/dev/shm`). Listening address, HTTPS and backups work as described for the source build below and in [docs/self-hosted.md](docs/self-hosted.md).

<a id="manual" name="manual"></a>
### From source

The examples below listen on `127.0.0.1` alone, on `PORT` (default `8080`). With `LISTEN_ADDRESS` unset the binary listens on every IPv4 interface. Set it to one IP address, such as `127.0.0.1` or `::1`, to listen on that address alone, or to `::` to listen on every IPv4 and IPv6 interface; filter IPv6 in the host firewall before you do. `HOST_BIND_ADDRESS` has no effect outside compose.

Requirements:

- Go 1.27.5+
- Node.js 22+

The server needs a secret key and an absolute path for its restore fence, a small file in an existing directory that your database backups skip ([Calendar Feed Restore Fence](docs/self-hosted.md#calendar-feed-restore-fence)). Here both are under `ovumcy-run` in your home directory:

```bash
git clone https://github.com/ovumcy/ovumcy-web.git
cd ovumcy-web
npm ci
npm run build
mkdir -p "$HOME/ovumcy-run/fence"
[ -e "$HOME/ovumcy-run/secret-key" ] || (umask 077 && openssl rand -hex 32 > "$HOME/ovumcy-run/secret-key")
export SECRET_KEY_FILE="$HOME/ovumcy-run/secret-key"
export CALENDAR_FEED_FENCE_PATH="$HOME/ovumcy-run/fence/calendar-feed.fence"
export COOKIE_SECURE=false   # plain HTTP; set true behind HTTPS
export LISTEN_ADDRESS=127.0.0.1   # this machine only; unset listens on every IPv4 interface
go run ./cmd/ovumcy
```

PowerShell, after the same `git clone`, `cd` and `npm` lines:

```powershell
New-Item -ItemType Directory -Force "$HOME\ovumcy-run\fence" | Out-Null
if (-not (Test-Path "$HOME\ovumcy-run\secret-key")) { node -e "console.log(require('crypto').randomBytes(32).toString('hex'))" | Set-Content "$HOME\ovumcy-run\secret-key" }
$env:SECRET_KEY_FILE = "$HOME\ovumcy-run\secret-key"
$env:CALENDAR_FEED_FENCE_PATH = "$HOME\ovumcy-run\fence\calendar-feed.fence"
$env:COOKIE_SECURE = "false"   # plain HTTP; set true behind HTTPS
$env:LISTEN_ADDRESS = "127.0.0.1"   # this machine only; unset listens on every IPv4 interface
go run ./cmd/ovumcy
```

The first `go run` compiles everything and prints nothing meanwhile, which can take some minutes. The server is ready when it prints `Ovumcy listening on`.

Open `http://127.0.0.1:8080/register`. The first sign-up asks for a setup code. Print it in a second terminal, in the same folder and with the same key:

```bash
SECRET_KEY_FILE="$HOME/ovumcy-run/secret-key" go run ./cmd/ovumcy setup-code
```

```powershell
$env:SECRET_KEY_FILE = "$HOME\ovumcy-run\secret-key"; go run ./cmd/ovumcy setup-code
```

The database is `data/ovumcy.db` in the folder you started from (`DB_PATH` changes it). Start it with the same key file and the same fence file every time. With another key everybody is signed out, and two-factor secrets and webhook addresses cannot be read. With another fence file the server takes the database for a restored backup and revokes every password.

Up and running? A ⭐ on the repository helps others find Ovumcy.

<a id="demo" name="demo"></a>
<a id="screenshots" name="screenshots"></a>
## Demo and Screenshots

<p align="center">
  <img src="docs/demo.gif" alt="Ovumcy demo — sign up, cycle setup, logging today, the calendar, and the dark theme" width="720">
</p>

<table>
  <tr>
    <th>Check today at a glance</th>
    <th>Review the month</th>
  </tr>
  <tr>
    <td><img src="docs/screenshots/dashboard.jpg" alt="Ovumcy dashboard with the cycle ring and ribbon, estimate qualifiers, and today's journal"></td>
    <td><img src="docs/screenshots/calendar.jpg" alt="Ovumcy calendar month with predicted days marked as estimates"></td>
  </tr>
  <tr>
    <th>Export what you need</th>
    <th>Use a comfortable dark theme</th>
  </tr>
  <tr>
    <td><img src="docs/screenshots/settings-export.jpg" alt="Ovumcy export settings screen"></td>
    <td><img src="docs/screenshots/dark-theme.jpg" alt="Ovumcy dashboard in the dark theme"></td>
  </tr>
  <tr>
    <th>See the estimated ovulation day</th>
    <th>Sign in to your own instance</th>
  </tr>
  <tr>
    <td><img src="docs/screenshots/today-ovulation.jpg" alt="Ovumcy Today screen on the estimated ovulation day: green ovulation state with estimate qualifiers and the medical disclaimer"></td>
    <td><img src="docs/screenshots/signin.jpg" alt="Ovumcy sign-in screen beside the botanical flower panel"></td>
  </tr>
  <tr>
    <th>Get started quickly</th>
    <th>Use it on a phone</th>
  </tr>
  <tr>
    <td align="center"><img src="docs/screenshots/register.jpg" alt="Ovumcy registration screen on a phone" width="300"></td>
    <td align="center"><img src="docs/screenshots/dashboard-mobile.jpg" alt="Ovumcy dashboard on a phone, light theme: estimate-qualified ribbon and cycle ring, the medical disclaimer and the tab bar" width="300"></td>
  </tr>
</table>

The privacy-safe hero demo asset pack, including the mobile install prompt capture contract, lives in [docs/hero-demo.md](docs/hero-demo.md).

<a id="why-ovumcy-exists" name="why-ovumcy-exists"></a>
<a id="how-ovumcy-is-different" name="how-ovumcy-is-different"></a>
## Why Ovumcy

Most cycle tracking apps start by asking you to sign up for a cloud account, then lean on analytics and third-party services you never really see.

Ovumcy goes the other way. You host it yourself, so the sensitive parts — your cycle history, your symptoms — stay with you. In return you get simple daily tracking and cycle insights that genuinely help, without handing your health data to a third-party service.

The table compares broad product models rather than specific brands, since privacy, export, and telemetry policies shift too often between apps to pin to names.

| Capability | Ovumcy | Local-first app | Cloud-first tracker |
| --- | --- | --- | --- |
| Self-hosted by the user or operator | :white_check_mark: | Device-local | :x: |
| No vendor account required | :white_check_mark: | :white_check_mark: | :x: |
| Multi-device browser access | :white_check_mark: | :x: | :white_check_mark: |
| No telemetry or ad trackers by product default | :white_check_mark: | Varies | Varies |
| Open data export | :white_check_mark: | Varies | Varies |
| Operator-controlled storage | :white_check_mark: | Device-only | :x: |

Ovumcy trades single-device simplicity for self-hosted control, operator-managed storage, and browser access from any device.

## Features

- Log the day-to-day: period days, flow intensity, symptoms, and free-form notes.
- Your own custom symptoms — create, rename, hide, or restore them, and past entries stay intact through all of it.
- Predictions for your next period, ovulation, fertile window, and cycle phase.
- Calendar and statistics views for spotting patterns over the longer term.
- Reminders, three ways: an in-app dashboard banner, webhook reminders to your own self-hosted ntfy/Gotify endpoint, and a private, read-only calendar (`.ics`) subscription.
- Install it to your phone's home screen — a web app manifest and install prompt, no service worker or offline cache.
- CSV and JSON export — for backups, for moving your data, or just for looking back.
- Restore from a JSON export in Settings — it adds the days you don't already have and fills the ones Ovumcy had filled in by itself; nothing you entered is overwritten or deleted.
- Optional OIDC sign-in in hybrid or SSO-only mode, with guarded owner auto-provision (it needs `REGISTRATION_MODE=open` written out) and provider logout.
- Optional TOTP two-factor authentication for owner sign-in, working with any RFC 6238 authenticator app (Google Authenticator, 1Password, Aegis, and the like). The recovery-code reset signs in without a separate TOTP step, the recovery code being the second factor; from v3.0.0 an operator-forced reset (`ovumcy reset-password <email>`) first asks for an authenticator code or the recovery code: see [Known disclosures](docs/security/known-disclosures.md#password-reset-issues-a-session-without-a-second-factor-challenge-accepted-design-decision).
- Speaks English, Russian, Spanish, French, German, Italian, Danish, and Malay.
- Runs self-hosted, either via Docker or as a single Go binary.

## How Predictions Work

Ovumcy works out ovulation, the fertile window, and your next period from the
dates you log. There are no sensors and no hormone readings involved; it is
calendar math, and the model is deliberately simple:

- Your next period is your last period start plus your typical cycle length (the
  median of your recent cycles).
- Ovulation is counted back from there. The luteal phase, from ovulation to the
  next period, is treated as about 14 days by default — and refined toward your
  own value when your temperature or cervical-mucus entries allow — so ovulation
  lands near cycle length minus the luteal length.
- The fertile window is the six days ending on ovulation day, since sperm can
  survive a few days and the egg about one.

These are estimates, not medical advice and not a form of contraception, and they
get less reliable for irregular cycles.

The full algorithm, with every constant and edge case, is in
[docs/cycle-prediction.md](docs/cycle-prediction.md). The worked examples there are
checked by reference tests, so the doc and the code stay in sync. You can read how
a prediction is made and check it against the numbers yourself.

## Reminders & Notifications

Ovumcy can surface an upcoming period or ovulation estimate through three self-hosted channels, all driven by the same prediction and the same owner-configurable lead time:

- **In-app dashboard banner** — shown automatically; the owner sets how many days ahead it appears (0–14, default 3) from Settings.
- **Webhook reminders** — the owner points Settings at their own webhook endpoint (a self-hosted ntfy, Gotify, or similar instance); delivery runs via the `ovumcy notify` CLI on your own schedule (cron, systemd timer, Docker one-shot, Task Scheduler) or an optional built-in scheduler, off by default (`REMINDER_SCHEDULER_ENABLED`).
- **Calendar (.ics) subscription** — the owner generates a private, read-only subscribe URL from Settings, shown once, for any calendar app that supports "subscribe by URL." Off on a new server until the operator sets `CALENDAR_FEED_ENABLED=true`.

An owner can also set webhook reminders for chosen cycle days, each with its own hour. The built-in scheduler checks those hourly; if you run `ovumcy notify` yourself, run it hourly for them.

Every reminder — banner, webhook payload, and calendar feed alike — carries the same medical-safety framing as the rest of the app: these are estimates, not medical advice or a method of contraception.

Full setup steps, exact environment variables, and the CLI reference are in [docs/notifications.md](docs/notifications.md).

## Supported Languages

| Language | Code |
| --- | --- |
| English | `en` |
| Russian | `ru` |
| Spanish | `es` |
| French | `fr` |
| German | `de` |
| Italian | `it` |
| Danish | `da` |
| Malay | `ms` |

All eight are full first-party UI localizations. Operators set the instance default with `DEFAULT_LANGUAGE` (any code above); users switch language from the UI without changing deployment defaults.

## Privacy and Security

- No analytics, ad trackers, or remote telemetry, and no outbound network calls in the default configuration. Outbound traffic only happens when an owner opts into it: the server talks to the configured identity provider when OIDC is enabled, and to the owner's own webhook endpoint when webhook reminders are configured. Nothing is ever sent to the Ovumcy project, and no egress happens that the operator or an owner did not configure (a PostgreSQL database at `DATABASE_URL` is the operator's own); see [docs/security/data-handling.md](docs/security/data-handling.md) for the canonical egress statement and [SECURITY.md → Outbound connections](SECURITY.md#outbound-connections) for the full list.
- The Ovumcy project receives no data from any instance. Whoever runs an instance for other people is the controller of that data; see [Who Is Responsible for the Data](docs/gdpr.md#who-is-responsible-for-the-data).
- First-party cookies only; see [docs/security/cryptography.md](docs/security/cryptography.md#cookies) for the full inventory and attributes.
- Data stays on infrastructure you control: SQLite by default, Postgres through the official example stacks.
- Health records are stored in the database unencrypted: only the TOTP secret, the reminder webhook URL and the stored provider-logout token are encrypted at the application layer, and nothing here is end-to-end or zero-knowledge encryption. Whoever can read the database file or a backup can read everything in it, so encrypting the disk and the backups is up to whoever hosts the instance; see [Encryption at Rest](docs/gdpr.md#encryption-at-rest-art-32).
- Automated security checks cover CodeQL, gosec, Trivy filesystem/container scans, and CycloneDX SBOM generation in GitHub Actions.
- Every published image is signed and attested; see [Verify the image](#verify-the-image) under Quick Start.

The security documentation index, the threat model, and the test-enforcement matrix are in [SECURITY.md](SECURITY.md). If you found a security issue, see its [Reporting a Vulnerability](SECURITY.md#reporting-a-vulnerability) section.

## Official Domains

Ovumcy operates only these domains and their subdomains:

- [ovumcy.com](https://ovumcy.com) — the main site and the self-hosted web tracker
- [ovumcy.app](https://ovumcy.app) — the mobile app site
- `ovumcy.cloud` — Ovumcy Cloud, a separate service for the mobile app; it does not host this web tracker
- [ovumcy.org](https://ovumcy.org) — redirects to ovumcy.com

The source code lives under [github.com/ovumcy](https://github.com/ovumcy). A site on any other domain is not run by Ovumcy, even if it uses the Ovumcy name. To report one that impersonates Ovumcy, email `security@ovumcy.com` (see [SECURITY.md](SECURITY.md#reporting-a-vulnerability)).

## Short FAQ

### Does Ovumcy require a cloud account?

No — you run it yourself, on your own server, with no vendor account in the middle.

### Where is the data stored?

On the server you deploy Ovumcy to. SQLite is the default and works out of the box; PostgreSQL is there when you want it for a more involved setup. Nothing leaves that server unless you switch it on yourself: the optional webhook reminders POST the predicted dates to a URL you choose, and a calendar app you subscribe to the `.ics` feed fetches those dates wherever it runs — onto Google's or Apple's servers if that is where your calendar lives.

### Does Ovumcy use analytics or ad trackers?

No. No analytics, no ad trackers, no telemetry baked in.

### Can I export my data?

Yes, and easily. Export to CSV or JSON whenever you like, so your records are always yours to take elsewhere. A JSON export can be restored from Settings: it adds the days the account doesn't have yet and fills the ones Ovumcy had filled in by itself. See [docs/export.md](docs/export.md) for the exact JSON shape, CSV columns, the restore rules, and the stability contract.

### Is there an HTTP API specification?

Yes. The canonical JSON surface lives at `/api/v1/*` and is described in [docs/openapi.yaml](docs/openapi.yaml) (OpenAPI 3.1). `/api/v1/*` is the stable contract for external clients and wrappers — see [CONTRIBUTING.md](CONTRIBUTING.md) for the API Stability Contract. Building a wrapper? Start with `GET /api/v1/users/current` to confirm the session subject, then branch on the documented status code plus `error_detail.category` for error handling.

### Do I need technical knowledge to install Ovumcy?

Not much. If you're comfortable with the basics of Docker, the quick start will get you there — the repository ships a `docker-compose.yml` with working defaults, so you're not starting from a blank page.

### Can I use a hosting provider's one-click Ovumcy?

Yes, but those offers are unofficial: no hosting provider is affiliated with the project. The provider can read everything on a server it administers, and its template may install an older release. Read [Third-Party and Managed Hosting](docs/self-hosted.md#third-party-and-managed-hosting) before you choose one.

### Is Ovumcy a medical product?

No. Ovumcy provides estimates and logs based on recorded data. It is not a medical device and should not be treated as diagnostic or treatment advice.

Period and fertile-window predictions in particular are statistical estimates derived from the cycle data you log. They are not a contraceptive method, a fertility treatment, or a substitute for medical care. Use a medically appropriate method when you need one.

## Configuration

Most self-hosted setups only need a small set of variables:

```env
TZ=UTC
DEFAULT_LANGUAGE=en
# Unset: sign-up creates the first account, then closes. open / closed override it.
REGISTRATION_MODE=
# The compose file reads the secret from ./secrets/ovumcy_secret_key. To use SECRET_KEY
# here instead, set it and delete the `secrets:` blocks; SECRET_KEY wins if both are set.
SECRET_KEY=
# SECRET_KEY_FILE=/run/secrets/ovumcy_secret_key
PORT=8080
HOST_BIND_ADDRESS=127.0.0.1
COOKIE_SECURE=false

DB_DRIVER=sqlite
DB_PATH=data/ovumcy.db
# DATABASE_URL=postgres://ovumcy:change-me@127.0.0.1:5432/ovumcy?sslmode=disable

TRUST_PROXY_ENABLED=false
PROXY_HEADER=X-Forwarded-For
TRUSTED_PROXIES=127.0.0.1,::1
```

The essentials:

- Always set a strong secret through `SECRET_KEY` or `SECRET_KEY_FILE`, for example from `openssl rand -hex 32`; a new server refuses a repetitive one. The file path must be readable by the running process, which for Docker means a path inside the container. If both are set, `SECRET_KEY` wins; when they hold different keys, boot logs a warning, since removing `SECRET_KEY` later switches keys, which ends sessions, and makes TOTP secrets and webhook URLs unreadable unless the key in use now is kept in `SECRET_KEY_PREVIOUS`. To replace the key, follow the [rotation steps](docs/self-hosted.md#rotating-the-key-without-losing-stored-fields).
- `DEFAULT_LANGUAGE` accepts `en`, `ru`, `es`, `fr`, `de`, `it`, `da`, and `ms` (unset or empty means `en`; a regional tag such as `de-AT` resolves to its base language). Any other value refuses the boot, and `ovumcy notify`, with an error listing the supported codes.
- `REGISTRATION_MODE` is `first-owner` (the default when unset), `open` or `closed`. Unset, the sign-up page creates the instance's first account and closes once any account exists. That first sign-up asks for the setup code that `ovumcy setup-code` prints on the server. Add further owners with `ovumcy users create`. `open` keeps self-service sign-up open to anyone who reaches the page; `closed` refuses even the first sign-up, for pre-provisioned instances.
- `COOKIE_SECURE` is on when unset, and sign-in then works only over HTTPS. Set `COOKIE_SECURE=true` when serving over HTTPS (it also turns on HSTS) and `COOKIE_SECURE=false` for plain HTTP. Enable `TRUST_PROXY_ENABLED` only behind a trusted reverse proxy.
- `HOST_BIND_ADDRESS=127.0.0.1` keeps the base compose path local. It is a compose setting, not an app setting: the binary ignores it. The app setting is `LISTEN_ADDRESS`, the IP address the binary listens on when run outside a container: unset, it listens on `PORT` on every IPv4 interface; `127.0.0.1` or `::1` keeps it on loopback; `::` adds every IPv6 interface.
- `AUDIT_LOG_ENABLED` is off by default. Enable it **before you need it**: it records only from the restart that turns it on and cannot cover the past. Without it, sign-ins, exports and account changes leave a short line that does not say whose account it was, and a tampered or revoked session cookie leaves none. The stream contains `user_id` and is as sensitive as the database, so plan its retention and access control when you turn it on. See [docs/security/logging.md](docs/security/logging.md#logging-policy); what to do when you suspect a compromise: [docs/incident-response.md](docs/incident-response.md).
- Keep database storage persistent, whether that is a SQLite volume/bind mount or operator-managed Postgres storage. Postgres requires `DATABASE_URL` (or `DATABASE_URL_FILE`).

Beyond the essentials:

- **Every variable, with defaults and comments:** [.env.example](.env.example).
- **Rate limits** (`RATE_LIMIT_*`): each limiter has a ceiling it cannot be widened past, let alone switched off; an out-of-range value is logged at boot and the default is used. Policy and ranges: [SECURITY.md › Rate Limits](SECURITY.md#rate-limits).
- **OIDC / SSO** (`OIDC_*`): optional, `hybrid` or `oidc_only` login modes, requires HTTPS plus `COOKIE_SECURE=true`; `OIDC_AUTO_PROVISION=true` also needs `REGISTRATION_MODE=open`, or the server refuses to start. A verified email claim matching an existing local account does **not** link automatically; linking needs a password-confirmed step-up or the operator CLI. Setup, the account-linking contract, and the provider compatibility matrix (Keycloak, authentik, Authelia, Pocket ID, Dex, ZITADEL): [docs/oidc.md](docs/oidc.md).
- **Deployment, reverse proxies, backups, restores, upgrades, Postgres:** [docs/self-hosted.md](docs/self-hosted.md).
- **Suspected compromise (what to pull from the logs, what to contain, rotate and restore, who to tell):** [docs/incident-response.md](docs/incident-response.md).

<a id="tech-stack" name="tech-stack"></a>
## Architecture

```text
Browser / Mobile Home Screen
            |
            v
   Reverse Proxy (optional)
            |
            v
       Ovumcy Server
            |
            v
SQLite (default) / PostgreSQL (advanced)
```

- **Browser UI**: server-rendered HTML templates with HTMX, plain JavaScript, and Tailwind CSS, plus mobile home-screen install support.
- **Go application**: a single service on Fiber and GORM that handles routing, templates, i18n, and domain logic.
- **Storage**: SQLite is the baseline default; Postgres is an advanced self-hosted option.
- **Deployment**: one binary or container, typically behind a reverse proxy.

For the internal layering, trust boundaries, and request lifecycle, see [docs/architecture.md](docs/architecture.md).

## Operator CLI

The binary includes a small local-only CLI for account provisioning, audit, removal, and emergency password reset. Treat it as operator-only access from a shell on the instance, never as remote administration.

```bash
go run ./cmd/ovumcy setup-code
go run ./cmd/ovumcy users create owner@example.com
printf '%s' "$OWNER_PASSWORD" | go run ./cmd/ovumcy users create owner@example.com
go run ./cmd/ovumcy users list
go run ./cmd/ovumcy users delete owner@example.com
go run ./cmd/ovumcy users delete owner@example.com --yes
go run ./cmd/ovumcy users delete --id 7
go run ./cmd/ovumcy users set-email --id 7 owner@example.com
go run ./cmd/ovumcy reset-password owner@example.com
go run ./cmd/ovumcy reset-password --id 7
go run ./cmd/ovumcy reset-password --full owner@example.com
go run ./cmd/ovumcy repair symptom-names
go run ./cmd/ovumcy link-oidc-identity owner@example.com --issuer https://idp.example.com --subject abc123
go run ./cmd/ovumcy healthcheck
go run ./cmd/ovumcy readycheck
```

- `setup-code` prints the code that the sign-up page asks for while the server holds no account. Start the server once first. The command reads `SECRET_KEY` as the server does, changes nothing, and refuses once an account exists or when `REGISTRATION_MODE` is `open` or `closed`, because no code is asked for then.
- `users create <email>` provisions an owner account, so an install script can set an instance up without opening registration, signing up, then closing it again. Run it once per person for household self-hosting: each owner's data stays isolated by `user_id`. `--skip-if-exists` makes re-runs idempotent (an existing email is skipped, never overwritten). Creating an account advances the calendar-feed restore fence, so like `users delete` it needs `CALENDAR_FEED_FENCE_PATH` set to the server's fence path; a skipped existing email needs none. The password never touches argv or the environment: an interactive terminal prompts twice with echo disabled, piped stdin supplies it as the first line. No recovery code is printed unless you pass `--show-recovery-code`, so none leaks into install logs; under `OIDC_LOGIN_MODE=oidc_only` none is issued at all, so run the command with the server's environment. No health data passes through provisioning; each owner completes onboarding on first sign-in.
- `users list` prints a minimal audit table: `id`, `email`, `role`, display name, onboarding state, and creation time.
- `users delete <email>|--id <id>` removes the account together with its health data, after an explicit `DELETE` confirmation that quotes the stored address, id, and role — unless `--yes` is given. It erases that account only: if the account got another address or role, or is gone, before the erasure, the command refuses and deletes nothing. An address matching more than one row is refused, naming the ids; retry with `--id`.
- `users set-email --id <id> <email>` re-homes one account to a new address. It is the repair for an account whose stored email predates strict sign-in normalization and can no longer be signed in to or addressed by email; it validates the new address under the sign-in rule, refuses one another account already answers to, leaves the health record untouched, and bumps `auth_session_version` because the address is the login identity. Runbook: [docs/self-hosted.md](docs/self-hosted.md#an-account-cannot-sign-in-after-upgrading-email-stored-in-a-legacy-form).
- `reset-password <email>|--id <id>` prompts for a new password, validates it against the password policy, writes its bcrypt hash, and atomically bumps `auth_session_version` so every existing session is invalidated. Use it when an owner has lost both their password and their recovery code. The password you type is temporary: the owner replaces it at the next sign-in, after the second factor if two-factor sign-in is on. The reset also ends the account's calendar-feed link and, like `users delete`, needs `CALENDAR_FEED_FENCE_PATH` set to the server's fence path. `--id` exists for the same legacy-row reason as `set-email`, and an ambiguous address is refused rather than resolved to whichever row the database returns first. `--full` is the compromise-recovery form: the same write also clears two-factor sign-in, the recovery code and the webhook endpoint and unlinks every OIDC identity, so nothing an intruder enrolled or linked survives the reset.
- `notify` runs one webhook reminder pass and is meant to be scheduled (cron, systemd timer, Docker one-shot, Task Scheduler), not run continuously; `REMINDER_SCHEDULER_ENABLED` runs the same pass in-process instead. `webhook show|set <email>` inspects or configures an owner's webhook settings from the shell, the same settings the Settings page writes; it has no `--id` form and refuses an ambiguous address. Both: [docs/notifications.md](docs/notifications.md).
- `repair` lists the offline data repairs the binary carries; each inspects and reports by default and changes nothing until `--apply`. Unlike every other subcommand it opens the database *without* applying migrations, because it exists for the case where a migration is refusing to run — which also stops the server, so there is no application to fix the data in. Today it carries `symptom-names`, for an account holding two symptoms under the same name. Runbook: [docs/self-hosted.md](docs/self-hosted.md#duplicate-rows-that-refuse-a-migration).
- `link-oidc-identity <email>|--id <id> --issuer <issuer> --subject <subject>` links an OIDC identity to an account that has no working sign-in left (an OIDC-only account whose provider changed); an account that can still sign in links from Settings instead. A new link signs out every session the account had open. Details: [docs/oidc.md](docs/oidc.md).
- `healthcheck` and `readycheck` are probes, not account tools: each requests the server's own listener (`127.0.0.1:$PORT`, or the address in `LISTEN_ADDRESS` when it names one) and exits non-zero on failure, so the shell-free image needs no `curl`. `healthcheck` (`/healthz`) is what the image's health check runs. `readycheck` (`/readyz`) is yours to run on demand to ask whether the process can actually serve; it is deliberately not the container health check. Details: [docs/self-hosted.md](docs/self-hosted.md).

Running the CLI against the shell-free container, and which subcommands need the server's restore fence: [docs/self-hosted.md](docs/self-hosted.md#running-the-operator-cli-against-the-container).

<a id="clients-and-deployment-models" name="clients-and-deployment-models"></a>
## Related Projects

This repository is the self-hosted all-in-one web application and server: one server, a browser UI reachable from any device. Two sibling projects cover the other shapes:

- [`ovumcy-app`](https://github.com/ovumcy/ovumcy-app) — the local-first mobile client for iOS and Android. Choose it for an on-device experience.
- [`ovumcy-sync-community`](https://github.com/ovumcy/ovumcy-sync-community) — optional self-hosted encrypted sync for the mobile app. Add it only when the app needs self-hosted backup, restore, or multi-device sync.

## Development

[CONTRIBUTING.md](CONTRIBUTING.md) has the setup, how to start the app and the checks of a pull request. All Go tests, from the repository root:

```bash
# scoped past node_modules/, where a vendored JS dep ships a .go file;
# -timeout 30m raises Go's 10-minute PER PACKAGE default, which internal/api
# outruns on a dev host (see TESTING.md)
go test ./cmd/... ./internal/... ./migrations/... ./scripts/... ./web/... -timeout 30m
```

Project structure:

- `cmd/ovumcy` - application entrypoint and runtime bootstrap
- `internal/api` - HTTP transport, handlers, and response mapping
- `internal/services` - domain logic
- `internal/db` - persistence, and the code that applies migrations
- `internal/cli` - operator commands
- `migrations/` - the SQL migration files, for SQLite and in `postgres/`
- `internal/templates` - HTML templates
- `web/` - JavaScript and styles: sources in `web/src`, built files in `web/static`
- `e2e/` - browser tests; `scripts/` - checks and build tools; `docs/` - documents

[Where to start reading](docs/architecture.md#where-to-start-reading) names the files that save a day, make a prediction and protect a sign-in.

CI runs staticcheck, `go vet`, tests, and the frontend build on pull requests; the merge queue repeats them on the commit that lands unless that exact tree already passed.
The post-merge run on `main` skips what is already proven and adds the cross-browser e2e, image-smoke and Postgres-smoke lanes and the image publish.
Dedicated security workflows run CodeQL plus `gosec`, `govulncheck`, Trivy filesystem/container scanning, and publish a CycloneDX image SBOM artifact for each scan run.

Beyond plain unit and integration tests, the suite uses property-based tests,
native fuzzing, reference-vector tests for the cycle math, and mutation testing to
verify the tests themselves catch real bugs. See **[TESTING.md](TESTING.md)** for
the full quality and security approach.

## Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md). For bugs and feature requests, open a [GitHub issue](https://github.com/ovumcy/ovumcy-web/issues).

## Support the Project

Ovumcy is free, has no ads or trackers, and keeps growing release by release. If it is useful to you:

- **Star the repository** ⭐ — it is the simplest way to help others find the project.
- **Report bugs and share ideas** in [GitHub Issues](https://github.com/ovumcy/ovumcy-web/issues).
- **Help with translations** — see [Supported Languages](#supported-languages) and [CONTRIBUTING.md](CONTRIBUTING.md).
- **Tell a friend** who wants a cycle tracker that keeps their data at home.

Want to support Ovumcy with a donation? Crypto options (Bitcoin, Monero, USDT, Ethereum) are on [ovumcy.com/support](https://ovumcy.com/support). If none of them works for you, write to [contact@ovumcy.com](mailto:contact@ovumcy.com).

<a id="roadmap" name="roadmap"></a>
## Releases

- Latest tagged release: `v3.1.0`.
- Release notes are published via GitHub Releases and [CHANGELOG.md](CHANGELOG.md).
- This README describes functionality that exists today, not roadmap items.

## License

Copyright (C) 2026 Ovumcy Contributors.

Ovumcy is licensed under AGPL v3. See [LICENSE](LICENSE) for the full text of the license.

If you run a modified version of Ovumcy as a network service, section 13 of the license
obliges you to make the complete source code of that version available to its users.

Third-party software redistributed with the built application (e.g. htmx) is listed with its
license in [THIRD_PARTY_LICENSES.md](THIRD_PARTY_LICENSES.md); the license files of the Go modules are in
[THIRD_PARTY_LICENSE_TEXTS.txt](THIRD_PARTY_LICENSE_TEXTS.txt). Images and release archives carry both, from
the first release after v3.1.0.

The license covers the code, not the Ovumcy name or logo; how those may be used, including by
hosting providers, is in [TRADEMARKS.md](TRADEMARKS.md).

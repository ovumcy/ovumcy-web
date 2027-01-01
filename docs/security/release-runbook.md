# Release runbook

The maintainer's procedure for cutting a release: signed tag → `Docker Image` workflow → human
approval in the `release-approval` environment → image publish, Docker Hub mirror and release
binaries. What a third party can check afterwards is in the [README](../../README.md#verify-the-image) and
[SECURITY.md](../../SECURITY.md#verifying-release-authenticity).

The tag-signing private key stays on the maintainer's machine and its offline backup. It is never
committed, never stored in a CI secret, and its passphrase is typed at the tool's prompt, never
passed as an argument.

## Repository guards

- **`release-approval` environment.** The tag run's `approve-release` job runs in it and waits for
  the maintainer's review; it deploys only from tags matching `v*`, holds no secret and its token
  has no permission. `publish` and `release-binaries` both need that job's success on a tag, so
  nothing is pushed to a registry, signed or attached to a release before a person approves. The
  rolling `:main` publish is not a release and does not wait.
- **`release` environment** holds the Docker Hub publishing credential, read by `publish` on `main`
  and on release tags alike and by `promote-latest`; it is deliberately not the approval gate, so `:main` keeps publishing
  unattended.
- **Tag rulesets on `refs/tags/v*`.** Only repository admins can create a `v*` tag; nobody can move
  or delete one. A wrong tag is never fixed in place: the next release takes a new version number.
- **Immutable releases.** A published GitHub release cannot have its assets replaced.
- **Registries.** GHCR has no tag-immutability setting. A release tag there is protected by the
  workflow, not the registry: tags are written only from the signed digest, and the promotion
  refuses a version or `sha-*` tag that already names another digest.

## 1. Tag-signing key (once)

SSH signing is the simpler option; GPG works the same way for `git tag -s`. Either way, the public
half goes to the GitHub account as a *signing* key and the private half never leaves the machine.

**SSH:**

```sh
ssh-keygen -t ed25519 -C "ovumcy release tags" -f ~/.ssh/ovumcy_tag_signing   # set a passphrase
gh auth refresh -h github.com -s admin:ssh_signing_key
gh ssh-key add ~/.ssh/ovumcy_tag_signing.pub --type signing --title "ovumcy release tags"

git config gpg.format ssh
git config user.signingkey ~/.ssh/ovumcy_tag_signing.pub
git config tag.gpgSign true

# local verification of SSH-signed tags needs an allowed-signers file
echo "$(git config user.email) namespaces=\"git\" $(cat ~/.ssh/ovumcy_tag_signing.pub)" >> ~/.ssh/allowed_signers
git config gpg.ssh.allowedSignersFile ~/.ssh/allowed_signers
```

**GPG:**

```sh
gpg --quick-generate-key "<name> <email>" ed25519 sign 2y   # <email> must be verified on the GitHub account
gpg --list-secret-keys --keyid-format long                  # note the key fingerprint
gh auth refresh -h github.com -s write:gpg_key
gpg --armor --export <fingerprint> | gh gpg-key add -
git config user.signingkey <fingerprint>
git config tag.gpgSign true
```

Keep an encrypted offline backup of the private key. If the key is lost or exposed, delete it from
the GitHub account and publish a new one; tags signed earlier stay verifiable only against the old
public key, so record the rotation in the release notes.

## 2. Release commit

The release commit is an ordinary change merged through the queue: the collected `changelog.d/`
fragments under a `## [X.Y.Z]` heading. The image references in the README, the compose files and
the example `.env` files are not part of it: they carry the image digest, which exists only after the
publish, so a follow-up change moves them with `go run ./scripts/imagepin -version vX.Y.Z`. Before
tagging, the commit's merge-queue and push runs of `ci.yml`, and its `security.yml` and `codeql.yml`
runs, must have completed successfully: the tag run refuses a commit without that proof, and a
refused tag cannot be moved or reused.

## 3. Signed tag

```sh
git fetch origin
git switch --detach origin/main        # the merged release commit
git tag -s v1.2.3 -m "v1.2.3"
git tag -v v1.2.3                      # must report a good signature
git push origin v1.2.3
```

## 4. Release run

Actions → "Docker Image" → the run for the tag. `verify-release-tag` runs at once; then
`approve-release` waits for review in the `release-approval` environment. Approve it only when the
tag and the commit the run page shows for this run are the ones just pushed (`git rev-parse
v1.2.3^{commit}`) and `git tag -v` reported a good signature; the job's summary records the
approved tag and commit once it has run. After approval `publish` builds, scans, signs and
promotes the image, the Docker Hub mirror is verified, and `release-binaries` builds and attests
the binaries into the draft release.

A failed job is re-run on its own (`gh run rerun <run-id> --failed`), never the whole run: a full
re-run asks for approval again and rebuilds, and a version or `sha-*` tag already written is never
re-pointed to a new digest. When `publish` refuses, its error names the way out: the
`promote-latest.yml` dispatch for a missing Docker Hub mirror, or a new release tag.

Never re-run `publish` after a check that follows the promotion fails (the public-tag check, the
mirror's checks), not even with `--failed`: the tags are already written, the write-once version
and `sha-*` tags refuse the second attempt, and that refusal buries the first attempt's cause. Read
the failed attempt's own log (`gh run view <run-id> --attempt 1 --log-failed`) and take the way out
its error names.

### When the run stopped after the tag was written

The image of `vX.Y.Z` is on GHCR, signed, and `publish` is red: Docker Hub refused the mirror, or a
check after the promotion failed. That run can no longer reach `release-binaries`, and it does not
have to. In this order:

1. Once the cause is gone, and the check of the new tag described below passes, dispatch
   `promote-latest.yml` as for every release. It copies the signed image to Docker Hub when it is
   missing there, and moves `latest`.
2. `gh workflow run release-binaries.yml --ref vX.Y.Z` builds and attests the binaries and creates
   the draft release, or refills it. `--ref` takes the tag itself: at a branch the run is refused.
   It first verifies the image on both registries against the tag and its commit, builds no image
   and writes no tag, so it may be repeated until the release is published.

The same dispatch replaces a `release-binaries` job that cannot be re-run any more, for example
because its one-day artifact has expired. It works for tags made after it was added; an older tag
carries a workflow file without that trigger. A pre-release, or a version below the highest stable
one, is refused by `promote-latest.yml`: when its mirror is missing, it needs a new tag.

### Moving `latest`

The tag run publishes and signs `vX.Y.Z` only; it never moves `latest`. Once the post-tag check in
section 5 passes for `vX.Y.Z` — `cosign verify` bound to `refs/tags/vX.Y.Z` and the tag's commit
(`--certificate-github-workflow-sha`), then `gh attestation verify` with `--source-ref` and
`--source-digest` — move `latest` with `gh workflow run promote-latest.yml --ref main -f tag=vX.Y.Z`.
That workflow re-verifies the signature and the provenance bound to the tag ref and the tag's exact
commit before it writes either registry. Promote the same day: until the dispatch, `latest` still
names the previous release and the daily signature-drift check is red on `latest` by design.

## 5. Check the result

Run the verification commands from the README against the new tag and its commit — the image
signature, the provenance and SBOM attestations, and the binaries' attestations — before
announcing the release.

`release-binaries` attaches the archives to a draft GitHub release. Publish it with
`gh release edit vX.Y.Z --draft=false`; until then the archives are not public, and afterwards the
release's assets cannot be replaced.

#!/usr/bin/env bash
# Does one commit build to one image, twice, from nothing?
#
#   reproducible-image.sh [platform]        (default linux/amd64)
#
# Builds the repo-root Dockerfile twice with no cache, each time on a builder
# created for that build alone, with the same pinned inputs the publish
# workflow uses (SOURCE_DATE_EPOCH = the commit's time, BUILD_REVISION = the
# commit, `rewrite-timestamp=true`), writes each result as an OCI layout and
# compares the digest of the per-platform IMAGE MANIFEST.
#
# The claim is exactly that: the manifest of one platform's image — its config,
# its layers and their timestamps — is the same bytes on every build of the
# commit. It is NOT a claim about the multi-platform index digest the registry
# serves: the index also lists the SBOM and provenance attestation manifests,
# which record the build's invocation and are switched off here so the
# comparison covers the image alone. Docker Hub and GHCR tags name the index.
# To compare against a published release, read that platform's manifest digest
# out of the published index (README, "Rebuild the image and compare").
#
# Needs docker with buildx, git, tar. Writes nothing to any registry. On a
# workstation: run it from a clean checkout of the commit to compare.
set -euo pipefail

platform="${1:-linux/amd64}"
repo_root="$(git rev-parse --show-toplevel)"
cd "$repo_root"

if [ -n "$(git status --porcelain --untracked-files=no)" ]; then
  echo "::error::the working tree has uncommitted changes, so the build would not be the commit's." >&2
  exit 1
fi

revision="$(git rev-parse HEAD)"
epoch="$(git log -1 --format=%ct HEAD)"
case "$epoch" in
  '' | *[!0-9]*)
    echo "::error::could not read the commit time of ${revision}." >&2
    exit 1
    ;;
esac

work="$(mktemp -d)"
builder=""
cleanup() {
  if [ -n "$builder" ]; then
    docker buildx rm --force "$builder" >/dev/null 2>&1 || true
  fi
  rm -rf "$work"
}
trap cleanup EXIT

build_once() {
  local n="$1" out="$work/image-$1.tar" listing digest
  builder="ovumcy-repro-$$-$n"
  docker buildx create --name "$builder" --driver docker-container >/dev/null
  docker buildx build \
    --builder "$builder" \
    --no-cache \
    --platform "$platform" \
    --provenance=false \
    --sbom=false \
    --build-arg "SOURCE_DATE_EPOCH=${epoch}" \
    --build-arg "BUILD_REVISION=${revision}" \
    --label "org.opencontainers.image.created=$(date -u -d "@${epoch}" +%Y-%m-%dT%H:%M:%SZ)" \
    --output "type=oci,dest=${out},rewrite-timestamp=true" \
    --file Dockerfile .
  docker buildx rm --force "$builder" >/dev/null
  builder=""
  # index.json of a single-platform layout lists exactly the image manifest.
  listing="$(tar -xOf "$out" index.json)"
  digest="$(printf '%s' "$listing" | grep -o 'sha256:[0-9a-f]\{64\}' || true)"
  digest="${digest%%$'\n'*}"
  if [ -z "$digest" ]; then
    echo "::error::build ${n} left no image manifest digest in its OCI layout." >&2
    exit 1
  fi
  printf '%s\n' "$digest"
}

first="$(build_once 1)"
second="$(build_once 2)"
echo "commit   ${revision}"
echo "platform ${platform}"
echo "build 1  ${first}"
echo "build 2  ${second}"

if [ "$first" != "$second" ]; then
  echo "::error::two clean builds of ${revision} gave different image manifest digests." >&2
  exit 1
fi
echo "reproducible: both builds produced ${first}"

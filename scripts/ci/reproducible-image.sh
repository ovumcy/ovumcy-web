#!/usr/bin/env bash
# Does one commit build to one image, twice, from nothing?
#
#   reproducible-image.sh [platform] [published-image-ref]   (default linux/amd64)
#
# Builds the repo-root Dockerfile twice with no cache, each time on a builder
# created for that build alone, with the same pinned inputs the publish
# workflow uses (SOURCE_DATE_EPOCH = the commit's time, BUILD_REVISION = the
# commit, `rewrite-timestamp=true`), writes each result as an OCI layout and
# compares the digest of the per-platform IMAGE MANIFEST.
#
# The image config carries labels, and the publish workflow stamps more of them
# than the commit decides (`org.opencontainers.image.version` is `main` on the
# push to main and `vX.Y.Z` on the tag). Given a published image ref
# (`ghcr.io/ovumcy/ovumcy-web@sha256:…`), the script replays that platform's
# labels from the published config and also compares the rebuild with that
# platform's manifest digest in the published index. Without one it sets only
# `created`, which is enough to compare two local builds.
#
# The claim is exactly that: the manifest of one platform's image — its config,
# its layers and their timestamps — is the same bytes on every build of the
# commit with the same labels. It is NOT a claim about the multi-platform index
# digest the registry serves: the index also lists the SBOM and provenance
# attestation manifests, which record the build's invocation and are switched
# off here so the comparison covers the image alone (README, "Rebuild the image
# and compare").
#
# Needs docker with buildx, git and tar.
# Writes nothing to any registry. On a workstation: run it from a clean
# checkout of the commit to compare.
set -euo pipefail
# bash 4.4+; the build commands inside build_once's $(...) also exit on their own,
# so bash 3.2 (macOS) runs the script without it.
shopt -s inherit_errexit 2>/dev/null || true

platform="${1:-linux/amd64}"
published="${2:-}"
repo_root="$(git rev-parse --show-toplevel)"
cd "$repo_root"

# Untracked files count: the Dockerfile copies whole source trees.
if [ -n "$(git status --porcelain)" ]; then
  echo "::error::the working tree has uncommitted or untracked files, so the build would not be the commit's." >&2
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
# git formats the time itself: `date -d` is GNU-only.
created="$(TZ=UTC0 git log -1 --format=%cd --date=format-local:%Y-%m-%dT%H:%M:%SZ HEAD)"
case "$created" in
  [0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]T[0-9][0-9]:[0-9][0-9]:[0-9][0-9]Z) ;;
  *)
    echo "::error::could not format the commit time ${epoch} of ${revision}." >&2
    exit 1
    ;;
esac

label_args=()
expected=""
if [ -n "$published" ]; then
  # A published ref names a multi-platform index, so `.Image` is keyed by platform.
  format='{{with index .Image "PLATFORM"}}{{range $k, $v := .Config.Labels}}{{$k}}={{$v}}{{println}}{{end}}{{end}}'
  labels="$(docker buildx imagetools inspect "$published" --format "${format//PLATFORM/$platform}")"
  labels="${labels%$'\n'}"
  if [ -z "$labels" ]; then
    echo "::error::${published} has no labels for ${platform} to replay." >&2
    exit 1
  fi
  while IFS= read -r label; do
    label_args+=(--label "$label")
  done <<<"$labels"
  os="${platform%%/*}" arch="${platform#*/}"
  format='{{range .Manifest.Manifests}}{{if and .Platform (eq .Platform.OS "OS") (eq .Platform.Architecture "ARCH")}}{{.Digest}}{{println}}{{end}}{{end}}'
  format="${format//\"OS\"/\"$os\"}"
  expected="$(docker buildx imagetools inspect "$published" --format "${format//\"ARCH\"/\"$arch\"}")"
  expected="${expected%%$'\n'*}"
  if [ -z "$expected" ]; then
    echo "::error::${published} lists no ${platform} image manifest." >&2
    exit 1
  fi
else
  label_args+=(--label "org.opencontainers.image.created=${created}")
fi

work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT

# One BuildKit for the rebuild and the publish: docker-image.yml's
# `Set up Docker Buildx` pins this same image, so a mismatch cannot come from a
# different builder. Pulled first with a bounded retry: an anonymous Docker Hub
# pull is refused now and then, and the pull alone is safe to repeat.
buildkit_image="moby/buildkit:v0.35.2@sha256:806a47f64ca083ba5729962932a9a5221cce2caf09948e20e671161835091f0c"
for attempt in 1 2 3; do
  if docker pull --quiet "$buildkit_image" >/dev/null; then
    break
  fi
  if [ "$attempt" -eq 3 ]; then
    echo "::error::could not pull ${buildkit_image} after 3 attempts." >&2
    exit 1
  fi
  sleep $((attempt * 10))
done

build_once() {
  local n="$1" out="$work/image-$1.tar" listing digest
  # Not `local`: the trap fires after the function returns. build_once runs
  # inside $(...), which the caller's EXIT trap does not reach.
  builder="ovumcy-repro-$$-$n"
  trap 'docker buildx rm --force "$builder" >/dev/null 2>&1 || true' EXIT
  docker buildx create --name "$builder" --driver docker-container --driver-opt "image=${buildkit_image}" >/dev/null || exit 1
  docker buildx build \
    --builder "$builder" \
    --no-cache \
    --platform "$platform" \
    --provenance=false \
    --sbom=false \
    --build-arg "SOURCE_DATE_EPOCH=${epoch}" \
    --build-arg "BUILD_REVISION=${revision}" \
    "${label_args[@]}" \
    --output "type=oci,dest=${out},rewrite-timestamp=true" \
    --file Dockerfile . >&2 || exit 1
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

if [ -n "$expected" ]; then
  echo "published ${expected}"
  if [ "$first" != "$expected" ]; then
    echo "::error::the rebuild differs from the ${platform} manifest of ${published}; a different BuildKit version can cause this on its own." >&2
    exit 1
  fi
  echo "matches the published ${platform} image manifest"
fi

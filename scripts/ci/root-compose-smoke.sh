#!/usr/bin/env bash
# Boots the repository root docker-compose.yml as shipped and checks that the app
# starts healthy with each way of passing the application secret:
#
#   scripts/ci/root-compose-smoke.sh <file|env|both>
#
#   file  the shipped default: ./secrets/ovumcy_secret_key mounted as a compose
#         secret, SECRET_KEY empty in .env;
#   env   an operator who keeps SECRET_KEY in .env: the override file removes the
#         secrets: blocks, as the compose file's comment tells them to;
#   both  an instance mid-upgrade: the file is mounted and SECRET_KEY is still in
#         .env, which takes precedence.
#
# OVUMCY_IMAGE picks the app image (default: the release the compose file pins).
# KEEP_STACK=1 leaves the stack up. Needs bash, openssl and docker compose with
# `!reset` support. The key is generated per run and never printed.
set -euo pipefail

mode="${1:-}"
case "$mode" in file | env | both) ;; *)
  echo "usage: $0 <file|env|both>" >&2
  exit 2
  ;;
esac

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
work="$(mktemp -d)"
project="ovumcy-root-smoke-$mode"
fail() { echo "root compose smoke FAILED [$mode]: $*" >&2; exit 1; }

cp "$root/docker-compose.yml" "$work/docker-compose.yml"
cd "$work"

overrides=(-f docker-compose.yml)
# container_name is fixed in the shipped file; a smoke run must not collide with
# an instance on the same host, and its volumes must be its own.
cat > docker-compose.smoke.yml <<EOF
services:
  ovumcy:
    container_name: $project
    pull_policy: missing
volumes:
  ovumcy_data:
    name: ${project}_data
  ovumcy_fence:
    name: ${project}_fence
EOF
if [ "$mode" = env ]; then
  cat > docker-compose.env.yml <<EOF
services:
  ovumcy:
    secrets: !reset []
secrets: !reset {}
EOF
  overrides+=(-f docker-compose.env.yml)
fi
overrides+=(-f docker-compose.smoke.yml)

compose() { docker compose -p "$project" "${overrides[@]}" "$@"; }
cleanup() {
  if [ "${KEEP_STACK:-}" != 1 ]; then
    compose down -v --remove-orphans >/dev/null 2>&1 || true
    rm -rf "$work"
  fi
}
trap cleanup EXIT

secret="$(openssl rand -hex 32)"
{
  echo "PORT=${SMOKE_PORT:-18080}"
  echo "REGISTRATION_MODE=closed"
  echo "SECRET_KEY_FILE="
  if [ "$mode" = file ]; then echo "SECRET_KEY="; else echo "SECRET_KEY=$secret"; fi
  if [ -n "${OVUMCY_IMAGE:-}" ]; then echo "OVUMCY_IMAGE=$OVUMCY_IMAGE"; fi
} > .env
if [ "$mode" != env ]; then
  mkdir -p -m 700 secrets
  (umask 077 && printf '%s\n' "$secret" > secrets/ovumcy_secret_key)
  # The image runs as uid 10001; without sudo the file is made world-readable.
  if sudo -n true 2>/dev/null; then
    sudo chown 10001:10001 secrets/ovumcy_secret_key
  else
    echo "note [$mode]: no sudo, so the secret file is made world-readable instead of owned by uid 10001" >&2
    chmod 644 secrets/ovumcy_secret_key
  fi
fi

compose config -q || fail "the compose file does not validate"
compose up -d --wait --wait-timeout 120 || {
  compose logs --no-color ovumcy 2>&1 | tail -20 >&2
  fail "the stack did not become healthy"
}
compose exec -T ovumcy /app/ovumcy healthcheck || fail "the healthcheck command failed"

# Which source the app read is in its boot log, which never carries the value.
boot_log="$(compose logs --no-color ovumcy 2>&1)"
case "$mode" in
  file) want='SECRET_KEY supplied via SECRET_KEY_FILE' ;;
  *) want='' ;;
esac
if [ -n "$want" ]; then
  grep -q "$want" <<<"$boot_log" || fail "the app did not read SECRET_KEY from the mounted secrets file"
else
  if grep -q 'SECRET_KEY supplied via SECRET_KEY_FILE' <<<"$boot_log"; then
    fail "SECRET_KEY in .env did not take precedence over the file"
  fi
fi
# The key must not appear in the container's own record when it came from a file.
if [ "$mode" = file ]; then
  if docker inspect "$project" | grep -qF "$secret"; then
    fail "the secret shows in docker inspect"
  fi
fi

echo "root compose smoke OK [$mode]: healthy"

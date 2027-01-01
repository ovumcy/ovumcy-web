#!/usr/bin/env bash
# Boots one reverse-proxy example stack from docs/examples/reverse-proxy/ exactly
# as shipped and checks what an operator relies on it for.
#
#   scripts/ci/proxy-stack-smoke.sh <caddy|caddy-postgres|nginx|nginx-postgres|traefik|traefik-postgres>
#
# OVUMCY_IMAGE picks the app image (default: the release the stack pins).
# KEEP_STACK=1 leaves the stack up for inspection. Needs bash, GNU sed and openssl
# (ubuntu-latest, Git Bash).
#
# The shipped files are copied, never edited, with two additions a test run cannot
# do without: a certificate (no public DNS name, so no ACME), and a second network
# that carries the test client. The client sits outside the stack's proxy subnet on
# purpose: inside it the app would trust it as a proxy.
#   - nginx reads ./certs, which the stack already mounts.
#   - traefik gets one more file in its dynamic directory declaring the certificate.
#   - caddy gets `local_certs` prepended as a global option and signs its own.
#
# Checks:
#   a) response headers through the proxy are the app's own, compared over
#      HTTP/1.1, HTTP/2 and HTTP/3 (the negotiated version is asserted): none
#      removed, none duplicated, none added beyond the proxy's own identification
#      and protocol-offer headers;
#   b) a client-sent X-Real-IP / X-Forwarded-For does not reach the upstream as the
#      client address, over HTTP/1.1 and over HTTP/3 (read from an echo upstream
#      standing in for the app), and rotating spoofed addresses does not escape
#      the app's sign-in limit;
#   c) http:// redirects to https:// on the same host and path;
#   d) sign-in works through the proxy (CSRF origin check, Secure session cookie);
#   e) the container healthcheck and /healthz pass, and the app secret arrives
#      through the stack's secrets file, not through `docker inspect`, with the
#      secret file and the TLS key 0600 and owned as the runbook says;
#   f) /readyz is refused at the edge in every spelling the app routes to it;
#   g) nginx stacks: the calendar-feed token reaches no nginx log in any
#      spelling the app routes to the feed, query string included.
set -euo pipefail
export MSYS_NO_PATHCONV=1

stack="${1:?usage: proxy-stack-smoke.sh <stack>}"
case "$stack" in
  caddy|caddy-postgres|nginx|nginx-postgres|traefik|traefik-postgres) ;;
  *) echo "unknown stack: $stack" >&2; exit 2 ;;
esac
proxy="${stack%-postgres}"
root="$(cd "$(dirname "$0")/../.." && pwd)"
src="$root/docs/examples/reverse-proxy/$stack"
project="ovumcy-proxy-smoke-$stack"
host="ovumcy.example.com"
# A curl built with HTTP/3 (`curl -V` lists HTTP3); no curlimages/curl tag is.
# Third-party, built 2024-11 (curl 8.11.0-DEV), digest-only so Dependabot does not
# track it: refresh by hand, checking `curl -V` still lists HTTP3.
client_image="alpine/curl-http3@sha256:b0cb55696adcaf5714958926a28ce78a5fa72f6a4aa8df2ec5b72f1cde8038e3"
echo_image="traefik/whoami:v1.11.0"
echo_container="$project-echo"
spoof="203.0.113.66"

fail() { echo "FAIL [$stack]: $*" >&2; exit 1; }

work="$(mktemp -d)"
cp -R "$src/." "$work/"
cd "$work"

compose() { docker compose -p "$project" -f docker-compose.yml -f docker-compose.smoke.yml "$@"; }
client() { compose exec -T client "$@"; }

cleanup() {
  status=$?
  if [ "$status" -ne 0 ]; then
    compose ps || true
    compose logs --tail 60 || true
  fi
  if [ "${KEEP_STACK:-}" != "1" ]; then
    docker rm -f "$echo_container" >/dev/null 2>&1 || true
    compose down -v --remove-orphans >/dev/null 2>&1 || true
    cd / && rm -rf "$work"
  else
    echo "stack kept: project $project in $work"
  fi
  exit "$status"
}
trap cleanup EXIT

# --- inputs the operator would supply -----------------------------------------
# No part of smoke@example.com or the host: the password policy refuses both.
password="Stack-$(openssl rand -hex 12)-aA1"
# Secret and TLS key follow the runbook: owner-only (0600) and handed to the user
# that reads them, uid 10001 for the app secret and root for the proxy's key
# (no proxy keeps DAC_OVERRIDE). A world-readable file would pass on a stack that
# an operator following the runbook cannot start. ubuntu-latest has passwordless
# sudo; a local run without it says what it did not exercise.
hand_to() {
  local uid="$1" file="$2"
  if sudo -n true 2>/dev/null; then
    sudo -n chown "$uid:$uid" "$file"
  elif [ -n "${CI:-}" ]; then
    fail "sudo is needed to hand $file to uid $uid as the runbook does"
  else
    echo "note [$stack]: no sudo, so $file is made world-readable instead of owned by uid $uid; the runbook's ownership is NOT exercised" >&2
    chmod 644 "$file"
  fi
}
secret="$(openssl rand -hex 32)"
mkdir -p -m 700 secrets
(umask 077 && printf '%s\n' "$secret" > secrets/ovumcy_secret_key)
hand_to 10001 secrets/ovumcy_secret_key
{
  echo "REGISTRATION_MODE=closed"
  echo "RATE_LIMIT_LOGIN_MAX=5"
  # A long window: on a loaded runner eight attempts can take longer than a minute.
  echo "RATE_LIMIT_LOGIN_WINDOW=15m"
  if [ -n "${OVUMCY_IMAGE:-}" ]; then echo "OVUMCY_IMAGE=$OVUMCY_IMAGE"; fi
  if [ "$stack" != "$proxy" ]; then echo "POSTGRES_PASSWORD=$(openssl rand -hex 24)"; fi
} > .env

mkdir -p certs
openssl req -x509 -newkey rsa:2048 -nodes -days 2 \
  -subj "/CN=$host" -addext "subjectAltName=DNS:$host" \
  -keyout certs/privkey.pem -out certs/fullchain.pem >/dev/null 2>&1
chmod 600 certs/privkey.pem
hand_to 0 certs/privkey.pem

proxy_extra=""
case "$proxy" in
  traefik)
    # The stack must reach its upstream by a file, never by the Docker socket.
    if grep -R -n -i -E 'docker\.sock|providers\.docker|^[[:space:]]*docker:' "$src" >/dev/null; then
      fail "the stack mentions the Docker socket or the docker provider"
    fi
    cat > smoke-tls.yml <<'EOF'
tls:
  certificates:
    - certFile: /smoke-certs/fullchain.pem
      keyFile: /smoke-certs/privkey.pem
EOF
    proxy_extra='    volumes:
      - ./certs:/smoke-certs:ro
      - ./smoke-tls.yml:/etc/traefik/dynamic/smoke-tls.yml:ro'
    ;;
  caddy)
    { printf '{\n\tlocal_certs\n}\n\n'; cat "$src/Caddyfile"; } > Caddyfile
    ;;
esac

cat > docker-compose.smoke.yml <<EOF
services:
  ovumcy:
    pull_policy: missing
  $proxy:
    ports: !reset []
    networks:
      internal: {}
      edge:
        aliases:
          - $host
$proxy_extra
  client:
    image: $client_image
    entrypoint: ["sleep", "1800"]
    networks:
      - edge
networks:
  edge: {}
EOF

# --- e) the stack comes up healthy --------------------------------------------
compose up -d --wait --wait-timeout 240
compose exec -T ovumcy /app/ovumcy healthcheck

# The secret arrived through the file, so the container's own record omits it.
boot_log="$(compose logs --no-log-prefix ovumcy 2>&1)"
grep -q 'SECRET_KEY supplied via SECRET_KEY_FILE' <<<"$boot_log" \
  || fail "the app did not read SECRET_KEY from the mounted secrets file"
inspected="$(docker inspect "$(compose ps -q ovumcy)")"
if grep -qF "$secret" <<<"$inspected"; then
  fail "docker inspect shows the app secret"
fi

if [ "$proxy" = "caddy" ]; then
  for _ in $(seq 1 30); do
    if compose cp caddy:/data/caddy/pki/authorities/local/root.crt ca.pem >/dev/null 2>&1; then break; fi
    sleep 1
  done
  [ -s ca.pem ] || fail "caddy did not write its local CA"
else
  cp certs/fullchain.pem ca.pem
fi
# Caddy keeps its root 0600, docker cp carries the mode, and the client's curl
# does not run as root.
chmod 644 ca.pem
compose cp ca.pem client:/tmp/ca.pem >/dev/null
curl_tls=(curl -sS --http1.1 --cacert /tmp/ca.pem)

ready=0
last_error=""
for _ in $(seq 1 30); do
  if last_error="$(client "${curl_tls[@]}" -o /dev/null "https://$host/healthz" 2>&1)"; then ready=1; break; fi
  sleep 1
done
[ "$ready" -eq 1 ] || fail "https://$host/healthz did not answer through the proxy: $last_error"
healthz="$(client "${curl_tls[@]}" "https://$host/healthz")"
grep -q '"status":"ok"' <<<"$healthz" || fail "/healthz through the proxy: $healthz"

# --- f) /readyz is refused at the edge in every spelling the app routes -------
# The app normalises the path (case, slashes, dot segments, percent-encoding)
# before routing, so each spelling is first proved to reach /readyz directly;
# one that does not would make its refusal below prove nothing.
readyz_spellings=(
  /readyz /READYZ /readyz/ //readyz /readyz// /x/../readyz /readyz/. /readyz/./
  /readyz/x/.. /./readyz /%72eadyz /read%79z /%52EADYZ /readyz%2f /readyz/%2e /%2e/readyz
)
routed=()
for spelling in "${readyz_spellings[@]}"; do
  direct="$(docker run --rm --network "${project}_internal" --entrypoint curl "$client_image" \
    -sS --path-as-is -w ' %{http_code}' "http://ovumcy:8080$spelling")"
  proxied="$(client "${curl_tls[@]}" --path-as-is -o /dev/null -w '%{http_code}' "https://$host$spelling")"
  echo "readyz spelling $spelling: app ${direct##* }, proxy $proxied"
  # A spelling the app does not route to /readyz (404) needs no refusal at the
  # edge; any other non-200 leaves the spelling unjudged, so it fails.
  [ "${direct##* }" = "404" ] && continue
  [ "${direct##* }" = "200" ] && grep -q '"status":"ok"' <<<"$direct" \
    || fail "control: the app answered '$direct' to $spelling, neither /readyz nor a 404"
  routed+=("$spelling")
  case "$proxied" in
    403|404) ;;
    *) fail "the proxy answered $proxied to $spelling, want its refusal: /readyz reached the public edge" ;;
  esac
done
[ "${routed[0]:-}" = "/readyz" ] || fail "control: the app does not answer /readyz directly, so no refusal above proved anything"

# --- g) the calendar-feed token reaches no nginx log in any spelling ----------
# The feed's subscribe URL carries a bearer token in its path. The app routes on
# the normalized path, so each spelling below reaches the feed; nginx must mask
# the token in its access log for all of them, and a query string must not bring
# one back. The error log is checked as well (level crit keeps request lines out).
if [ "$proxy" = "nginx" ]; then
  feed_token="smokefeedtokenQ7x2Lm9"
  query_token="smokequerytokenV4n8Rd1"
  feed_spellings=(
    "/calendar/feed/$feed_token.ics" "/./calendar/feed/$feed_token.ics"
    "//calendar/feed/$feed_token.ics" "/%63alendar/feed/$feed_token.ics"
    "/CALENDAR/Feed/$feed_token.ics" "/calendar%2ffeed%2f$feed_token.ics"
    "/x/../calendar/feed/$feed_token.ics" "/calendar/./feed/$feed_token.ics"
    "/calendar/feed/$feed_token.ics?t=$query_token"
  )
  for spelling in "${feed_spellings[@]}"; do
    client "${curl_tls[@]}" --path-as-is -o /dev/null "https://$host$spelling" || true
  done
  sleep 1
  feed_log="$(compose logs --no-log-prefix nginx 2>&1)"
  # Control: every request above was logged, and as the masked line.
  masked="$(grep -c '"GET /calendar/feed/:token.ics HTTP' <<<"$feed_log" || true)"
  [ "$masked" -eq "${#feed_spellings[@]}" ] \
    || fail "control: $masked of ${#feed_spellings[@]} feed requests were logged as the masked line"
  for secret in "$feed_token" "$query_token"; do
    if grep -qF "$secret" <<<"$feed_log"; then
      fail "an nginx log carries the feed token '$secret'"
    fi
  done
fi

# --- a) headers through the proxy are the app's own ---------------------------
normalize() {
  tr -d '\r' | sed -e '1d' -e '/^$/d' \
    | sed -E 's/^([^:]+):[ ]*/\L\1: /' \
    | grep -vE '^(date|content-length): ' \
    | sed -E -e 's/^(set-cookie: [^=]+)=[^;]*/\1=<value>/' -e 's/expires=[^;]*/expires=<time>/I' \
    | LC_ALL=C sort
}
docker run --rm --network "${project}_internal" --entrypoint curl "$client_image" \
  -sS --http1.1 -H 'Accept-Encoding: gzip' -D - -o /dev/null "http://ovumcy:8080/login" | normalize > direct.headers

for must in content-security-policy strict-transport-security x-frame-options x-content-type-options referrer-policy permissions-policy cross-origin-opener-policy cache-control; do
  grep -q "^$must: ." direct.headers || fail "the app's own response carries no $must, so the comparison would prove nothing"
done

# The same comparison per protocol the stack speaks to a client. The version curl
# reports is asserted: a client that fell back to HTTP/1.1 would make the h2 pass
# a repeat of the first.
compare_headers() { # curl flag, the version it must negotiate, what a proxy may add
  local flag="$1" want="$2" allowed_added="$3" got removed proxy_own added
  got="$(client curl -sS --cacert /tmp/ca.pem "$flag" -H 'Accept-Encoding: gzip' \
    -D "/tmp/$want.headers" -o /dev/null -w '%{http_version}' "https://$host/login")"
  [ "$got" = "$want" ] || fail "curl $flag negotiated HTTP/$got through the proxy, want HTTP/$want"
  client cat "/tmp/$want.headers" | normalize > "proxied-$want.headers"
  removed="$(LC_ALL=C comm -23 direct.headers "proxied-$want.headers" || true)"
  proxy_own="$(LC_ALL=C comm -13 direct.headers "proxied-$want.headers" | grep -E "$allowed_added" || true)"
  if [ -n "$proxy_own" ]; then echo "headers the proxy adds about itself over HTTP/$want:"; echo "$proxy_own"; fi
  added="$(LC_ALL=C comm -13 direct.headers "proxied-$want.headers" | grep -vE "$allowed_added" || true)"
  if [ -n "$removed" ] || [ -n "$added" ]; then
    echo "--- app only:"; echo "$removed"; echo "--- proxy only:"; echo "$added"
    fail "response headers differ through the proxy over HTTP/$want"
  fi
}
# What a proxy may add: only headers naming itself or its own protocol offer.
# `connection` is hop-by-hop and has no place in an HTTP/2 response.
# `alt-svc` is the proxy announcing its HTTP/3 listener: Caddy and Nginx add it to
# every response, Traefik to the TCP ones.
case "$proxy" in
  caddy) allowed_h1='^(server|via|alt-svc): '; allowed_h2="$allowed_h1"; allowed_h3="$allowed_h1" ;;
  nginx) allowed_h1='^(server|connection|alt-svc): '; allowed_h2='^(server|alt-svc): '; allowed_h3="$allowed_h2" ;;
  traefik) allowed_h1='^alt-svc: '; allowed_h2="$allowed_h1"; allowed_h3="$allowed_h1" ;;
esac
compare_headers --http1.1 1.1 "$allowed_h1"
compare_headers --http2 2 "$allowed_h2"
compare_headers --http3-only 3 "$allowed_h3"

# --- c) http redirects to https on the same host and path ---------------------
redirect="$(client curl -sS -o /dev/null -w '%{http_code} %{redirect_url}' "http://$host/login?next=1")"
case "$redirect" in
  "301 https://$host/login?next=1"|"308 https://$host/login?next=1") ;;
  *) fail "http://$host/login?next=1 answered '$redirect', want a permanent redirect to https on the same host and path" ;;
esac

# --- d) sign-in through the proxy ---------------------------------------------
printf '%s\n' "$password" | compose exec -T ovumcy /app/ovumcy users create smoke@example.com >/dev/null
anonymous="$(client "${curl_tls[@]}" -o /dev/null -w '%{http_code} %{redirect_url}' "https://$host/dashboard")"
case "$anonymous" in
  *"/login"*) ;;
  *) fail "an anonymous /dashboard answered '$anonymous', want a redirect to /login (the signed-in check below would prove nothing)" ;;
esac
login_page="$(client "${curl_tls[@]}" -c /tmp/jar -b /tmp/jar "https://$host/login")"
token="$(grep -oE 'name="csrf_token" value="[^"]+"' <<<"$login_page" | head -1 | sed -E 's/.*value="([^"]+)"/\1/')"
[ -n "$token" ] || fail "no csrf_token in /login"
sign_in() { # email password [extra curl args...]
  local email="$1" pass="$2"; shift 2
  client "${curl_tls[@]}" -c /tmp/jar -b /tmp/jar -o /dev/null -D /tmp/signin.headers -w '%{http_code}' \
    -H "Origin: https://$host" "$@" \
    --data-urlencode "csrf_token=$token" --data-urlencode "email=$email" --data-urlencode "password=$pass" \
    "https://$host/api/v1/sessions"
}
code="$(sign_in smoke@example.com "$password")"
signin_headers="$(client cat /tmp/signin.headers | tr -d '\r')"
grep -qiE '^set-cookie: __Host-ovumcy_auth=[^;]+;.*secure' <<<"$signin_headers" \
  || fail "sign-in answered $code without a Secure __Host-ovumcy_auth cookie: $(grep -oiE '^(HTTP[^ ]* [0-9]+|location: .*|set-cookie: [a-z_-]+)' <<<"$signin_headers" | cut -c1-80 | tr '\n' '|')"
signed_in="$(client "${curl_tls[@]}" -b /tmp/jar -o /dev/null -w '%{http_code} %{redirect_url}' "https://$host/dashboard")"
# An account the operator just created has not been set up, so its dashboard leads
# to the setup page: the one answer that shows the session was read.
[ "$signed_in" = "303 https://$host/onboarding" ] \
  || fail "the signed-in /dashboard answered '$signed_in', want '303 https://$host/onboarding'"

# --- b) spoofed client addresses ----------------------------------------------
# App level: every attempt names another address, and the limit still closes.
# The form answers a refused attempt with a redirect, so the refusal is read from
# the app's own log line.
limit_line='rate limit reached: method=POST'
# Captured, then matched: under pipefail a grep -q that exits on its match can
# fail the writer still feeding it.
app_log="$(compose logs --no-log-prefix ovumcy 2>&1)"
if grep -q "$limit_line" <<<"$app_log"; then
  fail "the sign-in limit was already spent before the spoofed attempts, so they would prove nothing"
fi
for i in $(seq 1 8); do
  sign_in "nobody$i@example.com" wrong-password -H "X-Real-IP: 198.51.100.$i" -H "X-Forwarded-For: 198.51.100.$i" >/dev/null
done
app_log="$(compose logs --no-log-prefix ovumcy 2>&1)"
grep -q "$limit_line" <<<"$app_log" \
  || fail "eight sign-in attempts under rotating spoofed addresses were never rate limited"

# Proxy level: an echo upstream takes the app's name and prints what it is sent.
# The IPv4 address on the edge network, by name: `hostname -i` prints every
# address the container has.
client_ip="$(docker inspect -f "{{(index .NetworkSettings.Networks \"${project}_edge\").IPAddress}}" "$(compose ps -q client)")"
[ -n "$client_ip" ] || fail "could not read the client's address on ${project}_edge"
compose stop ovumcy >/dev/null
docker rm -f "$echo_container" >/dev/null 2>&1 || true
docker run -d --name "$echo_container" --network "${project}_internal" --network-alias ovumcy "$echo_image" --port 8080 >/dev/null
compose restart "$proxy" >/dev/null
# HTTP/3 is a separate listener (QUIC, UDP) in every proxy: the same spoofed
# request must be discarded there too.
check_spoof() { # curl flag naming the protocol
  local flag="$1" echoed="" real_ip
  for _ in $(seq 1 30); do
    if echoed="$(client curl -sS --cacert /tmp/ca.pem "$flag" -H "X-Real-IP: $spoof" -H "X-Real-Ip: 203.0.113.67" -H "X-Forwarded-For: $spoof" -H "X-Forwarded-Proto: http" "https://$host/" 2>/dev/null)" \
      && grep -q '^GET / ' <<<"$echoed"; then break; fi
    echoed=""; sleep 1
  done
  [ -n "$echoed" ] || fail "the echo upstream did not answer through the proxy ($flag)"
  echoed="$(tr -d '\r' <<<"$echoed")"
  real_ip="$(grep -i '^x-real-ip:' <<<"$echoed" | sed -E 's/^[^:]+:[ ]*//')"
  [ "$real_ip" = "$client_ip" ] || fail "($flag) the upstream was sent X-Real-IP '$real_ip' (one line expected), want the client's own address $client_ip"
  forwarded_for="$(grep -i '^x-forwarded-for:' <<<"$echoed" | sed -E 's/^[^:]+:[ ]*//')"
  [ "${forwarded_for##*, }" = "$client_ip" ] || fail "($flag) the last X-Forwarded-For hop is not the client: '$forwarded_for'"
  grep -qi '^x-forwarded-proto: https$' <<<"$echoed" || fail "($flag) the upstream was not told the request arrived over https"
  if [ "$proxy" = "traefik" ]; then
    [ "$forwarded_for" = "$client_ip" ] || fail "($flag) traefik kept a client-sent X-Forwarded-For: '$forwarded_for'"
  fi
}
check_spoof --http1.1
check_spoof --http3-only

if [ "$proxy" = "traefik" ]; then
  # No dashboard or API: the path belongs to the upstream, and nothing listens on 8080.
  grep -q '^GET /api/rawdata ' <<<"$(client "${curl_tls[@]}" "https://$host/api/rawdata" | tr -d '\r')" \
    || fail "/api/rawdata was not handed to the upstream: Traefik's API is answering"
  if client curl -sS -m 3 -o /dev/null "http://$host:8080/api/rawdata" 2>/dev/null; then
    fail "something answers on the proxy's port 8080"
  fi
  # No access log: the requests above left no line naming a path or the client.
  proxy_log="$(compose logs --no-log-prefix traefik 2>&1)"
  if grep -E "/login|/api/v1/sessions|$client_ip" <<<"$proxy_log" >/dev/null; then
    fail "traefik logged request paths or the client address"
  fi
  acme_log="$(grep -i 'acme' <<<"$proxy_log" || true)"
  if grep -qi 'error\|unable' <<<"$acme_log"; then
    fail "traefik tried ACME although a certificate for $host was provided"
  fi
fi

echo "proxy stack smoke OK [$stack]: healthy + headers identical + spoofed addresses refused + http->https + sign-in"

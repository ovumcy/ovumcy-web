# Self-Hosted Operations Guide

Ovumcy's supported self-hosted baseline is a single application instance with a persistent SQLite volume, HTTPS at the edge, and a strong application secret. The goal of this guide is not to describe every possible deployment, but to define a production-safe path that ordinary self-hosters can follow without inventing their own operational rules.

## Contents

**Setting up**
- [Baseline Contract](#baseline-contract) · [Production Checklist](#production-checklist)
- [Configuration Profiles](#configuration-profiles) — [required](#required-in-all-deployments), [local/private](#localprivate-base-compose-path), [public reverse-proxy](#public-reverse-proxy-stack), [advanced knobs](#advanced-knobs)
- [Optional OIDC Sign-In](#optional-oidc-sign-in) · [Privacy Responsibility Split](#privacy-responsibility-split) · [Third-Party and Managed Hosting](#third-party-and-managed-hosting) · [Operator responsibilities (ASVS 5.0)](#operator-responsibilities-asvs-50)

**Putting it behind a proxy**
- [Reverse Proxy and HTTPS Contract](#reverse-proxy-and-https-contract) · [Reverse Proxy Examples](#reverse-proxy-examples)
- [Local/Private Postgres Stack](#official-localprivate-postgres-stack) · [Public Postgres Reverse-Proxy Stacks](#official-public-postgres-reverse-proxy-stacks) · [Using an Existing Traefik](#using-an-existing-traefik)

**Running it**
- [Health Checks by Deployment Mode](#health-checks-by-deployment-mode) — [operator CLI](#running-the-operator-cli-against-the-container) · [Concurrency on the SQLite Baseline](#concurrency-on-the-sqlite-baseline) · [Secret Handling and Rotation](#secret-handling-and-rotation) ([rotation steps](#rotating-the-key-without-losing-stored-fields))
- [Backup and Restore Contract](#backup-and-restore-contract) — [restoring a backup taken online](#restoring-a-backup-taken-online), [volume backup](#docker-named-volume-backup), [volume restore](#docker-named-volume-restore), [encrypting backups](#encrypting-backups), [post-restore verification](#post-restore-verification)
- [Calendar Feed Restore Fence](#calendar-feed-restore-fence)
- [Safe Upgrade Procedure](#safe-upgrade-procedure) · [Upgrading to 3.1.0](#upgrading-to-310) · [Upgrading to 3.0.0](#upgrading-to-300) · [Downgrading from v3.0.0 to v2.5.0](#downgrading-from-v300-to-v250) · [Downgrade Caveats](#downgrade-caveats) · [releases before v3.0.0](upgrade-history.md) · [Duplicate rows that refuse a migration](#duplicate-rows-that-refuse-a-migration)

**When something breaks**
- [Troubleshooting Baseline](#troubleshooting-baseline) · [Common Operator Scenarios](#common-operator-scenarios) · [Advanced Deployment Path](#advanced-deployment-path)

## Baseline Contract

Supported baseline assumptions:

- One Ovumcy instance per private deployment.
- Persistent storage for `/app/data`.
- A second, separate persistent location for `/app/fence`, which must **not** be part of your database backups. It holds the calendar-feed restore fence: [Calendar Feed Restore Fence](#calendar-feed-restore-fence).
- HTTPS termination at a trusted reverse proxy or load balancer.
- `COOKIE_SECURE=true` when traffic is served over HTTPS. Unset means on; a server opened over plain HTTP needs `COOKIE_SECURE=false`.
- `TRUST_PROXY_ENABLED=true` only when Ovumcy is actually behind your own trusted reverse proxy.
- Prefer a containerized reverse proxy stack where only the proxy publishes host ports.
- Keep Ovumcy's plain HTTP port internal to a private network or loopback-only.
- A strong, unique application secret provided through `SECRET_KEY` or `SECRET_KEY_FILE`.
- Optional OIDC is supported with `hybrid` and `oidc_only` login modes; it requires HTTPS, `COOKIE_SECURE=true`, and an `OIDC_REDIRECT_URL` that ends in `/auth/oidc/callback`.

Out of scope for this baseline:

- Hosted multi-tenant deployments.
- Shared databases across multiple independent users or organizations.
- Backup automation and disaster recovery orchestration beyond the manual operator workflow described here.

## Production Checklist

Before exposing Ovumcy outside localhost:

1. Generate a strong application secret into `./secrets/ovumcy_secret_key`, which the compose files mount and read through `SECRET_KEY_FILE` ([how to create it](#reverse-proxy-examples)), or set `SECRET_KEY` directly in `.env` and delete the `secrets:` blocks.
2. Use a persistent Docker volume or bind mount for the database path.
3. Put the app behind HTTPS and set `COOKIE_SECURE=true`.
4. Enable `TRUST_PROXY_ENABLED=true` only if the reverse proxy is under your control.
5. Set `TRUSTED_PROXIES` to the exact proxy IPs or network ranges you trust. With trust on, a range that covers every address (`0.0.0.0/0`, `::/0`, `::ffff:0:0/96`) and a `PROXY_HEADER` other than `X-Real-IP` or `X-Forwarded-For` boot, but log a startup `WARNING`: either can let a client choose its own address, or put every client in one rate-limit bucket.
6. Prefer a reverse proxy stack where the app service has no published host port at all.
7. Restrict who can access container logs, `.env`, backups, and the SQLite data volume.
8. Verify the container becomes healthy before relying on the deployment.

## Configuration Profiles

Treat configuration in three layers instead of one flat checklist.

### Required in all deployments

- Configure at least one strong secret source: `SECRET_KEY` directly or `SECRET_KEY_FILE` pointing to a readable in-container path. `SECRET_KEY` takes precedence if both are set.
- The underlying application secret must stay private and be backed up separately from SQLite data.
- `DB_DRIVER` must match the actual runtime you intend to use.
- Persistent database storage must exist for the engine you selected.
- You must know whether you are running the local/private base compose path or a public reverse-proxy stack before changing cookie and proxy settings.

### Local/private base compose path

Use the repository root `docker-compose.yml` for localhost, LAN, or other private-network deployments:

- The application secret is read from `./secrets/ovumcy_secret_key` (mounted read-only at `/run/secrets/ovumcy_secret_key`, `SECRET_KEY_FILE` pointing there); create the file before the first start, as described under [Reverse Proxy Examples](#reverse-proxy-examples). `SECRET_KEY` in `.env` still works and takes precedence once you delete the `secrets:` blocks from the compose file. An existing instance copies its current key from `.env` into the file, never a new one.
- `HOST_BIND_ADDRESS=127.0.0.1` is the safe default: compose publishes the app's port on host loopback only.
- If you intentionally want base-compose access from a private LAN, set `HOST_BIND_ADDRESS` to the specific private host IP you control before starting the stack.
- `HOST_BIND_ADDRESS` is read by `docker-compose.yml` alone, as the host side of the port publish; the app never reads it. The server listens on `PORT` on **every IPv4 interface** unless `LISTEN_ADDRESS` names one IP address. On a direct run, set `LISTEN_ADDRESS=127.0.0.1` (or `::1`) to keep the port off the network. To accept IPv6 clients, set `LISTEN_ADDRESS=::`, which listens on every IPv4 and IPv6 interface; first make sure the host firewall filters IPv6 as well as IPv4. `LISTEN_ADDRESS=0.0.0.0` is the same IPv4-only bind as leaving it unset. Inside a container leave it unset, since the port publish reaches the app on the container's own interface; with a plain `docker run`, publish it as `-p 127.0.0.1:8080:8080`, not `-p 8080:8080` (both `8080`s follow `PORT`).
- `COOKIE_SECURE=false` for plain HTTP, `COOKIE_SECURE=true` if you terminate HTTPS before the app. Write one of the two: unset means on, and over plain HTTP the browser then drops the sign-in cookies, so nobody can sign in. Some browsers make an exception for `localhost`, none for a LAN address.
- `TRUST_PROXY_ENABLED=false` unless you have explicitly placed Ovumcy behind your own trusted proxy.
- `PORT=8080` is the internal app port and is also used for the host publish target in the base compose path.

### Public reverse-proxy stack

Use one of the example stacks under `docs/examples/reverse-proxy/` for public HTTPS deployments:

- `COOKIE_SECURE=true`
- `TRUST_PROXY_ENABLED=true`
- `PROXY_HEADER=X-Real-IP` — see [Reverse Proxy and HTTPS Contract](#reverse-proxy-and-https-contract) below for why this must not point at `X-Forwarded-For`.
- `TRUSTED_PROXIES` must match the exact proxy IP or private Docker subnet used by that stack
- with `COOKIE_SECURE=true`, Ovumcy emits `Strict-Transport-Security: max-age=31536000; includeSubDomains` itself (HSTS follows a `COOKIE_SECURE=true` you wrote, not the unset default, and is toggled independently via `HSTS_ENABLED`), so the example proxy configs do not add a second HSTS policy; set `HSTS_ENABLED=false` if you must keep secure cookies without pinning browsers to HTTPS for a year
- `REGISTRATION_MODE` — unset (`first-owner`), the sign-up page creates the first account and closes once any account exists. That first sign-up asks for a setup code, which `docker compose exec ovumcy /app/ovumcy setup-code` prints on the server, so a stranger who finds a fresh instance cannot take it. The code comes from `SECRET_KEY`, stays the same after a restart, and is asked for again if the last account is deleted. It is only as hard to guess as the key: a server started with `SECRET_KEY_ALLOW_WEAK=true` under a weak key has a weak code. `REGISTRATION_MODE=closed` refuses even the first sign-up, so you create every account with the CLI. `open` keeps sign-up open to anyone. Closed mode refuses self-service registration and OIDC auto-provisioning alike (with OIDC enabled, the app will not boot with `OIDC_AUTO_PROVISION=true` unless `REGISTRATION_MODE=open`), so create each account with `ovumcy users create <email>` ([Running the operator CLI against the container](#running-the-operator-cli-against-the-container)). An owner who already has an account, or an OIDC identity linked to one, still signs in.
- `WEBHOOK_BLOCK_PRIVATE_ADDRESSES` — keep the private-address block on for every multi-owner instance, so one owner's reminder webhook cannot probe services on your private network. Its default: on unless `REGISTRATION_MODE=closed` (so on under the unset `first-owner` mode too), so a closed instance with more than one owner needs `WEBHOOK_BLOCK_PRIVATE_ADDRESSES=true`. Leave it off only on a closed single-household instance whose webhooks target a LAN ntfy or Gotify endpoint. Cloud metadata (`169.254.169.254`) is refused whatever the setting.

The example stacks pass the runtime settings the app reads through from the `.env` file beside the compose file (or the shell), including the three above, and a repository test keeps it that way. A short list is fixed by the stack's own wiring and ignores `.env`: `PORT` and `LISTEN_ADDRESS` are not passed at all (the proxy configs and the published port address the app on 8080, on the container's own interface); `DB_PATH` (SQLite stacks) and `CALENDAR_FEED_FENCE_PATH` (every stack) name a file inside a volume the stack mounts, and the postgres stacks do not pass `DB_PATH` at all; the postgres stacks fix `DB_DRIVER` and build `DATABASE_URL` from their own postgres service, so they do not pass `DATABASE_URL_FILE` either; every stack fixes `TRUST_PROXY_ENABLED` (`false` on the local postgres stack, `true` behind a proxy), and the proxy stacks also fix `COOKIE_SECURE`, `PROXY_HEADER` and `TRUSTED_PROXIES` to match the proxy they ship. `OVUMCY_WEBHOOK_URL`, which the operator CLI reads for a single invocation, is deliberately not passed either, and `CALENDAR_FEED_FENCE_REQUIRE_MOUNT` is set by the image. Change those by editing the compose file, not `.env`. The same is not true of a compose file copied from an earlier release: its `environment:` list names only the settings that release knew, and anything it omits is silently left at the application default — `REGISTRATION_MODE=closed` in your `.env` would then change nothing. When you upgrade, replace the compose file with the new release's ([Safe Upgrade Procedure](#safe-upgrade-procedure)).

Do not start from the base compose file and then expose `8080` publicly as a shortcut. The supported public path is the dedicated proxy stack where only the reverse proxy publishes host ports.

### Advanced knobs

These settings are valid, but they are not required for a safe first deployment:

- `TZ` and `DEFAULT_LANGUAGE` (`en`, `ru`, `es`, `fr`, `de`, `it`, `da`, `ms`; unset means `en`) for operator preference. Any other code refuses the boot with an error listing the supported ones, because a default with no catalogue would serve pages and the API without the medical disclaimer.
- `DB_PATH` (default `data/ovumcy.db`) if you need the SQLite file somewhere other than the default inside the data volume. The bundled compose files already set it to `/app/data/ovumcy.db`; you only touch it for a non-standard layout or when running the binary or the operator CLI outside compose. Leave `?` out of the path: the SQLite driver reads everything from the first `?` on as its own options, so the database is the file named by the part before it. Such an instance keeps opening that file, and every start names it in a warning.
- `RATE_LIMIT_*` variables if you need stricter or looser local policy — every endpoint's default and its two variable names are tabulated in [docs/security/auth-policy-and-rate-limits.md](security/auth-policy-and-rate-limits.md). Each `*_MAX` has a ceiling and each `*_WINDOW` is held to 1s–24h (1m–24h for the login, register, forgot-password, 2FA-challenge and password-reset-redeem windows, whose pairs are also held to at most 30 requests per minute); a value outside its range is logged at boot and replaced by the default, never applied. `.env.example` lists every ceiling.
- `AUDIT_LOG_ENABLED` (default `false`) if you want per-action security-event lines for incident investigation — enable it before you need it, because it records only from the restart that turns it on and cannot cover the past ([Incident Response](incident-response.md)). They stay on the host and never leave it, but they carry `user_id` and role, so treat the resulting stream as the same sensitivity class as the database and plan retention for it. Full contract in [docs/security/logging.md](security/logging.md).
- `LOG_FORMAT` (default `text`) if a log collector should receive one JSON object per line: set `json`. The same values are written and masked the same way in both formats ([Format](security/logging.md#format)). Any other value refuses the boot, naming the key and the value.
- `REMEMBER_ME_TTL_DAYS` (default `30`, 8-365) if owners open the app less often than once a month and keep being signed out. A remembered sign-in also ends after 7 days without use, so for this raise `REMEMBER_ME_IDLE_TIMEOUT` (next entry) too. `REMEMBER_ME_TTL_DAYS` sets how long a sign-in with *Remember me* ticked lasts; the lifetime is absolute: using the app does not extend it, and only a security change made on that device (password, 2FA, recovery code, clearing data, linking or unlinking a sign-in provider) starts a fresh one. Raising the value applies to sign-ins from the restart on. While the value stays lowered, every longer session is refused on its next request; this is a filter, not a revocation — raising the value again admits those sessions back, so to end them for good have the owner change the password or sign out. A longer value keeps a session cookie taken from a device usable for longer; a password change, a 2FA change or regenerating recovery codes still signs out every other device at once. A set value that is not a whole number from 8 to 365 refuses the boot, naming the key and the value.
- `SESSION_IDLE_TIMEOUT` (default `30m`) and `REMEMBER_ME_IDLE_TIMEOUT` (default `168h`, 7 days) if owners are signed out too soon after they stop using the app, or not soon enough. The first is for an ordinary sign-in, the second for one with *Remember me* ticked: a session unused for that long has to sign in again. Values are durations such as `45m` or `12h` (there is no `d` unit): from `5m` to `168h` for the first and to `8760h` for the second. `0` turns that limit off, which leaves only the full lifetime of the sign-in (7 days, or `REMEMBER_ME_TTL_DAYS`). A longer limit, or none, keeps a device left open or a session cookie taken from one usable for longer, so the server then prints a warning on every start. Any other value refuses the boot, naming the key and the value. Use is recorded in the database: while the database takes no write, even a session in use ends once the limit has passed.
- `TOTP_ACCEPT_NEXT_CODE` (default `false`). A two-factor code is accepted for the current 30-second step and the one before it. `true` also accepts the next step's code, for an authenticator whose clock runs ahead of the server's. A code is then usable before its time, so the server prints a warning on every start; correct the clocks instead where you can. Accepted values are `1`/`true`/`yes`/`on` and `0`/`false`/`no`/`off`; anything else refuses the boot.
- `REQUIRE_TOTP` (default `false`) if every account on this server must use two-factor sign-in (same accepted values; anything else refuses the boot). Sign-in is not refused. A signed-in account without two-factor sign-in, sessions already open included, is held at the two-factor setup page until it is set up: pages redirect there, API calls answer `403 two-factor setup required`, and only setting it up, setting the local password that setup asks for, the language switch and signing out work. An account that signs in only through SSO sets a local password from the setup page first, through a fresh sign-in at the provider; leave the setting off if your provider already asks for a second factor. Turning two-factor sign-in off stays possible, to replace an authenticator, and the account is held again until it is set up. What the requirement does not do:
  - **The first setup proves only the password.** Until an account has set it up, anyone who knows its password can set it up with their own authenticator. Where that is a risk, have owners set it up before you expose the server.
  - **Calendar feed links and webhooks go on.** They do not use a session.
  - **A held account cannot export or delete its data.** It sets two-factor sign-in up first (any authenticator app), or you unset the variable and restart; `ovumcy users delete` removes an account from the command line.
  - **Setup needs the account's local password.** An owner who signs in through SSO and no longer knows the local password their account has cannot finish it: give them a new one with `ovumcy reset-password <email>`. An SSO-only account whose provider cannot complete the fresh sign-in, or that is left on a server with OIDC turned off, cannot set one at all; unset the variable for as long as that lasts.
- `SECRET_KEY_PREVIOUS` or `SECRET_KEY_PREVIOUS_FILE` (unset by default) holds the old key during a rotation, so that stored encrypted fields stay readable until `ovumcy reencrypt-fields` has moved them to the new one ([steps](#rotating-the-key-without-losing-stored-fields)). Every start warns while it is set. Both at once, or a file that is empty or cannot be read, refuses the start.
- `SECRET_KEY_ALLOW_WEAK` (default `false`) starts a new server under a weak key. A server with no account and no earlier start refuses a key that can be guessed: fewer than 10 distinct characters, one repeated block, or a UTF-16 file with less than 32 characters of text. The better answer is a new key from `openssl rand -hex 32`, which costs nothing while no data is sealed under the old one. With `true` the server starts, and every start prints a warning that names the setting, and another about the key while it is weak. A server that has already run is never refused for this, only warned, with or without the setting. Accepted values are `1`/`true`/`yes`/`on` and `0`/`false`/`no`/`off`; anything else refuses the boot.
- `REQUEST_HEADERS_MAX_BYTES` (default `16384`, 4096-65536) if a proxy in front adds so many headers that every request answers `431`; see [Behind a forward-auth proxy](#behind-a-forward-auth-proxy). A set value that is not a whole number in that range refuses the boot, naming the key and the value.
- `MAX_OPEN_CONNECTIONS` (default `1000`, 100-100000) if you serve so many people at once that new connections are refused, or run the app in less than 512 MiB; see [Open connections](#open-connections). A set value that is not a whole number in that range refuses the boot, naming the key and the value.
- `PUBLIC_BASE_URL` (unset by default) — the origin owners reach the instance at, for example `https://ovumcy.example.com`. The calendar-feed subscribe URL is built from it. Unset, the server names no host: the reveal page fills in the address open in the browser, and with JavaScript off it shows only the path and asks for the server's address in front. The `Host` and `X-Forwarded-Host` headers are never used for this URL. Only an origin is accepted: a value with a path, query, fragment or credentials, or without `http://`/`https://`, refuses the boot, naming the key; so does an `http://` origin while `COOKIE_SECURE` is on (the default), since the URL carries the feed's token.
- optional OIDC variables when you want the login page to offer external sign-in: `OIDC_ENABLED`, `OIDC_ISSUER_URL`, `OIDC_CLIENT_ID`, `OIDC_CLIENT_SECRET` (or `OIDC_CLIENT_SECRET_FILE`, see below), `OIDC_REDIRECT_URL`, `OIDC_CA_FILE`, `OIDC_LOGIN_MODE`, `OIDC_RESPONSE_MODE`, `OIDC_AUTO_PROVISION`, `OIDC_AUTO_PROVISION_ALLOWED_DOMAINS`, `OIDC_ALLOWED_EXTRA_AUDIENCES` (empty unless the provider always adds an ID-token audience, as ZITADEL does), `OIDC_LOGOUT_MODE`, and `OIDC_POST_LOGOUT_REDIRECT_URL`. Leave `OIDC_RESPONSE_MODE` at its `form_post` default; set it to `query` only for providers that cannot form-post the callback (Dex, better-auth, Pocket ID <2.7) — the code then travels in the callback URL, inert without the PKCE verifier but logged by proxies. See [docs/oidc.md → Response mode](oidc.md#response-mode).
- `CALENDAR_FEED_ENABLED` (unset by default) — whether this server offers the read-only calendar (`.ics`) feed. A new server starts with it off. The subscribe link has to carry its secret in the URL, because calendar apps send nothing else, so the calendar app, its provider and any proxy that logs full paths hold a value that reads the owner's estimated days. `true` accepts that and prints a warning on every start; `false` turns the feed off for everyone, and stored links answer `404` until it is turned on again. Unset on a server upgraded from v3.0.x or earlier, the first start looks for a feed link: if any account has one, the feed stays on and the same warning asks you to choose; if none has, the feed is off. That answer is recorded and does not change when a link is later rotated or revoked; a start with `false` ends it, and so does a start the [restore fence](#calendar-feed-restore-fence) reads as a restore, so removing the variable afterwards, or restoring an older backup, leaves the feed off and only `true` brings it back. A start under `CALENDAR_FEED_FENCE_OPTOUT=true` whose fence is missing or cannot be written ends it as well, so on a server that runs that way set `true` if owners use the feed. One exception remains: once the old fence file is usable again, a backup from before that period can turn the feed on. Keep `CALENDAR_FEED_ENABLED=false` set there instead of removing it. A value that is not a boolean refuses the boot.
- `CALENDAR_FEED_FENCE_PATH` (the image sets `/app/fence/calendar-feed.fence`) only for a non-standard layout, or when you run the binary outside compose. What it is and why the location matters: [Calendar Feed Restore Fence](#calendar-feed-restore-fence)
- `PROXY_HEADER` (default `X-Forwarded-For`) — set it to the header your trusted proxy overwrites with the real client IP; the example stacks set `X-Real-IP`
- `DB_DRIVER=postgres` plus `DATABASE_URL=...` (or `DATABASE_URL_FILE=...`, see below) when you intentionally move the app runtime to Postgres, either through the bundled local/private Postgres stack or an operator-managed database service
- `WEBHOOK_ALLOW_HTTP` (default `false`) and `WEBHOOK_ALLOWED_PORTS` (unset: 443 and 8443) if an owner's reminder webhook is a LAN service on plain `http` or another port. `WEBHOOK_ALLOW_HTTP=true` also adds port 80 to the default ports; `WEBHOOK_ALLOWED_PORTS` replaces the default with a comma-separated list, or `any`. Each logs a warning on every start while it allows more than the default, and a value the app cannot read refuses the boot, naming the key. Details: [Scheme and port](notifications.md#webhook-scheme-and-port).
- `WEBHOOK_BLOCK_PRIVATE_ADDRESSES` (default: on unless registration is closed — see the list above) makes the webhook-reminder pass refuse delivery to private/loopback/link-local targets (including RFC 6598 CGNAT `100.64.0.0/10`, `0.0.0.0/8`, `fec0::/10`, `64:ff9b:1::/48`, every IPv6 transition form wrapping a private IPv4 — NAT64, 6to4, Teredo, IPv4-compatible, IPv4-translated and ISATAP; an operator-chosen network-specific NAT64 prefix is not recognised — and every other range the IANA special-purpose registries record as not globally reachable, such as RFC 2544 benchmarking space, the documentation prefixes and the reserved `240.0.0.0/4`); a closed instance whose ntfy/Gotify lives on the same LAN leaves it unset. The owner's "send test message" answer time tells open, closed and filtered ports apart for every destination the address policy allows; with it off that includes private addresses on your network. Webhook deliveries ignore `HTTPS_PROXY`; a host whose only egress is an HTTP proxy cannot deliver them. See [docs/notifications.md](notifications.md) for enabling and scheduling webhook notifications.
- `REMINDER_SCHEDULER_ENABLED` (default `false`) and `REMINDER_SCHEDULER_HOUR` (default `9`, local hour 0-23) only if you want the server process itself to run the daily webhook-reminder pass on a schedule, instead of (or in addition to) scheduling `ovumcy notify` externally. See [docs/notifications.md](notifications.md#the-built-in-daily-scheduler) for the full contract.

## Optional OIDC Sign-In

OIDC is supported in two public login modes:

- `OIDC_LOGIN_MODE=hybrid` keeps the local username/password flow alongside SSO;
- `OIDC_LOGIN_MODE=oidc_only` closes the public local login, register, and forgot-password routes server-side — a direct request is refused before anything else runs, not merely hidden from the page.

[docs/oidc.md](oidc.md#current-contract) owns the account contract; what an operator has to decide here is:

- **A verified email claim never signs anyone in on its own.** Ovumcy uses an existing `(issuer, subject)` link when there is one; an email that merely matches an existing account is refused as a sign-in and redirected to `/login` with a message pointing at Settings — there is no unauthenticated confirmation page. Completing the link takes one of two authorised paths: sign in with the existing method and use Settings' **Link an OIDC identity** (the account's current password to start, then a fresh interactive re-authentication at the provider — TOTP is not asked again separately, the provider re-authentication stands in for it — and then a confirmation page naming the returned identity, where the link is made), or, with no working sign-in at all, the operator's `ovumcy link-oidc-identity` command. Nothing you can configure relaxes that — it is what stops a provider that can assert an email address from taking over the account.
- `OIDC_AUTO_PROVISION=true` may create a new `owner` account only when `REGISTRATION_MODE=open`, and `OIDC_AUTO_PROVISION_ALLOWED_DOMAINS` narrows that to a domain allowlist.
- Auto-provisioned users start without a local password and must set one later in `Settings` if they want recovery codes or password-confirmed sensitive actions.

Operator checklist for OIDC:

- serve Ovumcy through HTTPS and set `COOKIE_SECURE=true`;
- set `OIDC_REDIRECT_URL` to the public HTTPS URL ending in `/auth/oidc/callback`;
- if the provider uses a private or internal CA, mount a readable PEM bundle into the container and point `OIDC_CA_FILE` at that in-container path;
- keep `OIDC_CLIENT_SECRET` private just like `SECRET_KEY` and `.env`; `OIDC_CLIENT_SECRET_FILE` takes a secret file path instead, the same pattern as `SECRET_KEY_FILE` below (`OIDC_CLIENT_SECRET` wins if both are set).
  Neither is read while `OIDC_ENABLED` is off, so a stale secret file path does not block the boot of an instance that has OIDC disabled;
- prefer the dedicated reverse-proxy stacks for public deployments so the callback URL and cookie policy stay aligned;
- use `OIDC_LOGOUT_MODE=auto` when you want provider logout when available but do not want logout to break on providers that do not expose an end-session endpoint;
- use [docs/oidc.md](oidc.md) for provider-specific recipes, rollout guidance, flow details, and troubleshooting.

## Privacy Responsibility Split

Ovumcy itself provides:

- no analytics or third-party trackers in the core product;
- first-party cookies and sealed auth-related cookies;
- local SQLite storage under your deployment;
- documented backup/restore and proxy patterns that avoid leaking the plain app port publicly.

The self-hoster must still provide:

- host, VM, or NAS security and OS patching;
- TLS certificates, DNS, and reverse-proxy correctness for public access;
- access control for `.env`, backups, logs, and the persistent data volume;
- backup retention, off-host copy strategy, and recovery discipline;
- native Postgres backup/restore tooling and operational ownership if the advanced Postgres path is used, including the bundled local/private Postgres stack;
- network exposure policy, firewall rules, and any administrator access controls around the server.

## Third-Party and Managed Hosting

Some hosting providers offer Ovumcy as a one-click app. None of them is affiliated with the Ovumcy project, and the project does not review or endorse them. What may be offered under the Ovumcy name is set out in [TRADEMARKS.md](../TRADEMARKS.md). If you use one:

- **The provider can read your data.** Whoever administers the server can read the database, its backups and `SECRET_KEY`; on a managed server that includes the provider. Ovumcy keeps your records from other accounts and from the network, not from the administrator of the machine it runs on.
- **Check which release it installs.** A provider's template pins a version and does not upgrade itself. Compare it with the latest release in [CHANGELOG.md](../CHANGELOG.md), and find out whether the provider upgrades existing installs or leaves that to you ([Safe Upgrade Procedure](#safe-upgrade-procedure)).
- **Change a password you typed into the provider's panel.** A panel that creates your account from a password you enter there has seen that password. After the first sign-in, change it in Settings (which also signs out every other session) and generate a recovery code.
- **Hosting for other people adds obligations.** If the instance holds other people's data, you need a data processing agreement with the provider: [docs/gdpr.md](gdpr.md).

## Operator responsibilities (ASVS 5.0)

Ovumcy is one process that serves plain HTTP and writes its logs to stdout and stderr. Everything around it — TLS, the proxy, the database link, log storage, egress policy — is yours. Each entry below names an [OWASP ASVS 5.0](https://github.com/OWASP/ASVS) requirement, what you must do, a command that shows it holds on your instance, and what the app already does. `HOST` stands for your public hostname. The settings named here are described in full under [Configuration Profiles](#configuration-profiles) and [Reverse Proxy and HTTPS Contract](#reverse-proxy-and-https-contract).

### Transport and cookies

**V3.3.1, V3.3.3, V12.2.1 — HTTPS only, Secure and `__Host-` cookies**
- *You:* terminate TLS in front of the app, keep the app port off the network (no published host port in the proxy stacks; `LISTEN_ADDRESS` or `HOST_BIND_ADDRESS` on a direct run), and do not set `COOKIE_SECURE=false`.
- *Verify:* `curl -sI https://HOST/login` shows `Set-Cookie` lines for `__Host-ovumcy_csrf` with `Secure`, and `curl -sI http://HOST:8080/` from outside the host fails to connect. At boot the log has no `WARNING: COOKIE_SECURE=false` line.
- *App:* `COOKIE_SECURE` is on unless you turn it off. Every cookie then carries `Secure` and a prefix (`__Host-` for the auth, CSRF and preference cookies, `__Secure-` for the path-scoped OIDC logout-bridge cookie, which cannot take `__Host-`). The app sends HSTS when `COOKIE_SECURE=true` or `HSTS_ENABLED=true` is written; the unset default does not turn it on. With `COOKIE_SECURE=false` cookies carry no `Secure` attribute and no prefix, and every boot logs that warning. The app itself listens on plain HTTP on every IPv4 interface unless `LISTEN_ADDRESS` says otherwise.

**V3.4.1 — Strict-Transport-Security (HSTS)**
- *You:* on an HTTPS server, turn it on: write `COOKIE_SECURE=true`, or `HSTS_ENABLED=true`. This is recommended for every server with a public HTTPS address, and the requirement is met only once you have done it. Do it when every service on this host name and its subdomains is reachable over HTTPS: browsers then refuse plain HTTP for all of them, on every port, for a year.
- *Verify:* `curl -sI https://HOST/login` shows `Strict-Transport-Security: max-age=31536000; includeSubDomains`, and the start line of the log says `hsts=true`.
- *App:* it does not send the header by default, because the year-long rule also binds other services on the same host name and a browser cannot be told to forget it over plain HTTP. The example proxy stacks write `COOKIE_SECURE=true`, so they send it. `HSTS_ENABLED=false` keeps it off whatever `COOKIE_SECURE` says.

**V4.1.2 — HTTP-to-HTTPS redirects**
- *You:* decide what your proxy redirects. All three example proxies redirect port 80 to HTTPS for every path, API paths included (Caddy by default; Nginx with `return 301`; Traefik with a permanent entry-point redirection).
- *Verify:* `curl -sI http://HOST/api/v1/days/2026-01-01` shows the redirect status and a `Location: https://` header, with no body served from the app.
- *App:* issues no redirect to HTTPS itself. Point every API client and calendar subscription at the `https://` URL, so a client that sends `http://` fails visibly instead of being redirected silently. Under `PUBLIC_BASE_URL` an `http://` origin is refused while `COOKIE_SECURE` is on.

**V4.1.3 — headers set by the proxy cannot be overridden by the client**
- *You:* use a proxy that overwrites `X-Real-IP` with the peer address (the example configs do), keep `TRUST_PROXY_ENABLED=true` only behind a proxy you control, and list in `TRUSTED_PROXIES` the proxy's own address (`/32`), not a subnet other containers share.
- *Verify:* read the proxy config for the overwrite (`header_up X-Real-IP {remote_host}` in the Caddyfile, `proxy_set_header X-Real-IP $remote_addr;` in `nginx.conf`; Traefik discards client-sent forwarding headers while `forwardedHeaders.insecure` is off), and check `TRUSTED_PROXIES` with `docker compose config | grep TRUSTED_PROXIES`. Anything inside the trusted network can still name any client address, which is why the trusted set stays minimal.
- *App:* the rate limiters key on the rightmost `X-Forwarded-For` hop that is not in `TRUSTED_PROXIES`; with `PROXY_HEADER=X-Real-IP` the value is the one your proxy wrote. A trusted peer can set both headers, but neither reaches the calendar-feed URL: its host is `PUBLIC_BASE_URL`, or the address open in the browser when that is unset.

**V12.1.1, V12.1.2 — TLS versions and cipher suites**
- *You:* the proxy owns both. The Nginx examples set `ssl_protocols TLSv1.2 TLSv1.3`; the Caddy and Traefik examples set no protocol or cipher option and use those servers' defaults for the version you run. If you need a stricter or older-client-compatible set, configure it in the proxy.
- *Verify:* `nmap --script ssl-enum-ciphers -p 443 HOST` lists the protocol versions and suites offered; `openssl s_client -connect HOST:443 -tls1_1 </dev/null` must fail to negotiate.
- *App:* has no TLS listener, so no version or suite to configure.

**V12.2.2 — publicly trusted certificates**
- *You:* use a certificate from a public CA. Caddy and Traefik examples obtain one through ACME (Traefik over the TLS-ALPN challenge, so port 443 must be reachable from the internet); Nginx uses the certificate you mount. A private CA is fine for a private instance, but then every client must trust it.
- *Verify:* `openssl s_client -connect HOST:443 -servername HOST -verify_return_error </dev/null` ends with `Verify return code: 0 (ok)`; renew before expiry and watch the proxy log for ACME failures.
- *App:* does not manage certificates. For OIDC it verifies the provider against the system roots, and also accepts the CAs in `OIDC_CA_FILE` when you name one.

**V12.3.3 — the proxy-to-app hop**
- *You:* keep it on loopback or a private Docker network that only the proxy and the app share. If the proxy runs on another host, carry the hop inside an encrypted tunnel between the two (WireGuard, or an encrypted overlay network).
- *Verify:* `docker compose ps` shows no host port published for the `ovumcy` service in a proxy stack, and `docker network inspect <network>` lists only the containers you expect.
- *App:* the hop is plain HTTP by design; the examples terminate TLS only at the proxy.

**V12.3.4 — trusted certificates between your own services**
- *You:* when the app reaches a database over TLS, use `sslmode=verify-full` and name the one CA it may trust with `sslrootcert` ([TLS between the app and Postgres](#tls-between-the-app-and-postgres)). `sslmode=require` accepts any certificate.
- *Verify:* the URL in `DATABASE_URL_FILE` carries both `sslmode=verify-full` and `sslrootcert`.
- *App:* the bundled stacks have no TLS link between their services. `OIDC_CA_FILE` adds your CA to the system roots and does not replace them, so for a provider with a private certificate the app does not trust that CA alone.

**V12.3.1 — encrypted links for everything else**
- *You, database:* the bundled Postgres stacks connect with `sslmode=disable`, which is acceptable only on the stack's own single-host network. For a database anywhere else follow [TLS between the app and Postgres](#tls-between-the-app-and-postgres). The SQLite default has no network database link.
- *You, webhook:* leave `WEBHOOK_ALLOW_HTTP` and `WEBHOOK_ALLOWED_PORTS` unset. A reminder webhook is an owner-entered URL, and the app then sends only to `https://` on port 443 or 8443. With `WEBHOOK_ALLOW_HTTP=true` a reminder sent to an `http://` endpoint leaves the host unencrypted.
- *Verify:* `docker compose exec ovumcy ovumcy webhook show <email>` prints the stored destination for an account (see [Running the operator CLI against the container](#running-the-operator-cli-against-the-container)); for the database, check that the URL in `DATABASE_URL_FILE` carries `sslmode=verify-full`.
- *App:* OIDC issuer, redirect and post-logout URLs must be `https://` or the boot is refused. Webhook delivery refuses redirects, resolves the host once and dials the address it checked. It refuses a scheme or port that is not allowed, at save and again at delivery, and honours no `HTTPS_PROXY`.

### Sessions

**V7.4.5 — ending sessions as an administrator**
- *You:* there is no in-app administrator. Use the operator CLI from shell access to the host or container.
- *Verify:* after the command, the account's old cookie gets the sign-in page, not the app.
- *App:* `ovumcy reset-password <email>` and `ovumcy users set-email <old> <new>` end that account's sessions in the same database write; `ovumcy users delete` removes the account. Rotating `SECRET_KEY` ends every session of every account, with the consequences listed under [Secret Handling and Rotation](#secret-handling-and-rotation). There is no command that ends only the sessions of one account without changing its credentials or login identity; the owner can end any device's session under *Signed-in devices* in Settings.

### Communications, secrets and credentials

**V13.1.1 — inventory of what the app talks to**
- *You:* allow exactly the connections below and no others.
- *Verify:* on a default install, capture traffic from the container (for example `docker run --rm --net container:<ovumcy> nicolaka/netshoot tcpdump -ni any not port 8080`) while using the app: nothing leaves.

| Connection | When | Where to | Protocol |
| --- | --- | --- | --- |
| Reverse proxy to app | always, behind a proxy | the app's `PORT` (8080) | HTTP, private network |
| In-container health probe (`ovumcy healthcheck`, `readycheck`) | always | the app's own listener, on loopback | HTTP |
| Postgres | `DB_DRIVER=postgres` | the host in `DATABASE_URL` | PostgreSQL, TLS per `sslmode` |
| OIDC provider | `OIDC_ENABLED=true` | the issuer origin in `OIDC_ISSUER_URL` and the endpoints its discovery document names on that origin | HTTPS |
| Reminder webhook | an owner saves a webhook and the reminder pass runs (`ovumcy notify`, or `REMINDER_SCHEDULER_ENABLED=true`) | any public host the owner enters; private ranges refused by default unless `REGISTRATION_MODE=closed`, cloud-metadata addresses always | HTTPS on port 443 or 8443; HTTP or other ports only if `WEBHOOK_ALLOW_HTTP` or `WEBHOOK_ALLOWED_PORTS` allows them |

- *App:* the default install (SQLite, no OIDC, no webhook) opens no outbound connection. The only place a user chooses an external location is the reminder webhook.

**V13.2.1, V13.2.3 — database credentials**
- *You:* the SQLite default has no inter-component channel to authenticate. With Postgres, give the app its own database role and a long random password (`openssl rand -hex 24`), and rotate it when staff or hosts change. To use a client certificate instead of a password, require one for that role in `pg_hba.conf` (`hostssl <db> <role> all cert`), issue one whose common name is the role name, and add `sslcert` and `sslkey` to the TLS URL from [TLS between the app and Postgres](#tls-between-the-app-and-postgres), with both files mounted read-only and readable by uid `10001`. The bundled stacks refuse to start while `POSTGRES_PASSWORD` is empty, and the templates ship no default value; do not paste an example password from any tutorial.
- *Verify:* `docker compose config` exits non-zero while `POSTGRES_PASSWORD` is empty; `docker compose exec postgres psql -U <user> -d <db> -c '\du'` lists the roles that exist.
- *App:* has no built-in credential. The database URL and the OIDC client secret are static values the app reads once at boot: a replaced password needs a restart, and the app requests no short-lived credential itself.

**V13.2.2 — least privilege of the database role**
- *You:* on an external database, create a dedicated role that owns only the application's database; it needs no superuser and no rights on other databases. In the bundled stacks the role named by `POSTGRES_USER` is the image's bootstrap superuser of that private instance, so share that Postgres with nothing else.
- *Verify:* `psql -c '\du <role>'` shows no `Superuser`, `Create role` or `Create DB` attribute on an external role.
- *App:* runs as uid `10001` with every capability dropped and a read-only root filesystem ([Container hardening](#container-hardening-and-resource-limits)). It runs its own schema migrations at boot, so its database role needs DDL rights on its own database; no migration creates a Postgres extension.

**V13.2.4, V13.2.5 — allowlist of outbound destinations**
- *You:* the app ships no allowlist of outbound hosts. If you want one, enforce it outside the app: a default-deny egress rule for the `ovumcy` container (a firewall rule, or an internal-only Docker network) that opens only the connections in the table above.
- *Verify:* in the app's network namespace, an address you did not allow is unreachable: `docker run --rm --net container:<ovumcy> busybox:stable wget -T 5 -qO- http://203.0.113.1/` must time out or be refused.
- *App:* the OIDC endpoints are pinned to the configured issuer origin. A webhook may go only to `https` on port 443 or 8443, unless `WEBHOOK_ALLOW_HTTP` or `WEBHOOK_ALLOWED_PORTS` widens that, but there is no allowlist of hosts: any public host an owner enters can be reached. The app works with no route out at all.

**V13.3.1 — secrets management**
- *You:* keep secrets in files, not the environment: `SECRET_KEY_FILE`, `DATABASE_URL_FILE`, `OIDC_CLIENT_SECRET_FILE`, mounted read-only and readable by uid `10001` ([Reverse Proxy Examples](#reverse-proxy-examples)). The app supports no vault or key-management service; an agent of your vault can write these files, and the app reads a new value at its next start (a new `SECRET_KEY` only as [Secret Handling and Rotation](#secret-handling-and-rotation) describes). A secret passed as an environment variable is shown by `docker inspect`; the bundled Postgres stacks build `DATABASE_URL` that way, so their database password is visible to anyone with access to the Docker daemon.
- *Verify:* `docker inspect <ovumcy> --format '{{json .Config.Env}}'` contains no `SECRET_KEY=` entry and no key value; `ls -l secrets/` shows mode `600` in a `700` directory.
- *App:* the image contains no secret, and a key shorter than 32 bytes or a known placeholder refuses the boot.

### Logs

**V16.1.1, V16.2.3 — what is logged, where it goes, how long it stays**
- *You:* the app has no retention of its own; set it where the logs land.

| Layer | What it writes | Where | Retention and access |
| --- | --- | --- | --- |
| Ovumcy | request line (status, latency, method, sanitized path), always-on diagnostics, boot lines, and either `security event:` lines (`AUDIT_LOG_ENABLED=true`) or the short `account event:` lines, which name no account ([format and fields](security/logging.md)) | request and database lines to stdout, the rest to stderr; it opens no log file and has no syslog or remote sink | the container runtime's: set `logging:` limits ([Log retention](#container-hardening-and-resource-limits)); same access class as the database |
| Reverse proxy | per its own config; the Nginx example writes an access log with the calendar-feed token masked, the Caddy and Traefik examples write none | proxy container | the proxy's own; if you add an access log, mask `/calendar/feed/<token>.ics` first |
| Database | per Postgres settings | Postgres container | your Postgres logging settings |

- *Verify:* `docker compose logs --no-log-prefix ovumcy | head` shows only the lines above; `docker inspect <ovumcy> --format '{{json .HostConfig.LogConfig}}'` shows the driver and the limits you set.
- *App:* nothing is written to a file or sent to a service: only to stdout and stderr.

**V16.2.4 — a format a log processor can read**
- *You:* set `LOG_FORMAT=json` if your collector parses fields.
- *Verify:* every line of `docker compose logs --no-log-prefix ovumcy` parses as a JSON object.
- *App:* text by default; `json` covers what goes through its loggers, not a Go runtime panic or command output ([Format](security/logging.md#format)).

**V16.4.2 — protecting logs from access and change**
- *You:* restrict who can read container logs and the log driver's files on the host, and ship a copy to a store the application's host cannot rewrite if you need tamper evidence. Treat the stream as sensitive as the database: it can carry `user_id` values and webhook destination hostnames.
- *Verify:* `ls -l /var/lib/docker/containers/<id>/*-json.log` (default driver) shows it readable by root only.
- *App:* writes no log file of its own, so protection and immutability are those of your runtime and host.

**V16.4.3 — logs to a separate system**
- *You:* this is an operator task; the app ships nothing off the host. Use a Docker logging driver (journald with persistent storage, syslog, a collector) pointing at a system outside the host, and alert on the lines [Incident Response](incident-response.md#triage) names. With `LOG_FORMAT=json` use the JSON spelling given there, because the audit fragments of the text format match nothing. Do not alert on `401` alone: a wrong password from the sign-in form is logged as `303`.
- *Verify:* restart the container and find its `Ovumcy listening on` banner line on the receiving system.
- *App:* emits to stdout and stderr only. None of the shipped compose files configures a forwarder.

## Reverse Proxy and HTTPS Contract

The supported reverse proxy path is intentionally narrow:

- TLS terminates at your own reverse proxy.
- The preferred public deployment path is a dedicated Docker bridge network where:
  - the `ovumcy` service has no published host port;
  - only the reverse proxy publishes `80/443`;
  - proxy-to-app traffic stays on the internal Docker network.
- Ovumcy continues to listen on plain HTTP at `:8080` inside that private network.
- `COOKIE_SECURE=true` is mandatory once the public site is HTTPS-only.
- The proxy passes on the response headers Ovumcy sends, those starting with `X-Ovumcy-` included. Without
  `X-Ovumcy-Answer` the pages treat every save, export and restore as unanswered.
- `TRUST_PROXY_ENABLED=true` is valid only when every trusted proxy IP or internal proxy subnet is explicitly listed in `TRUSTED_PROXIES`.
  Each entry must be a literal IP in canonical form (`10.0.0.1`, `2001:db8::1`) or a CIDR range (`10.0.0.0/8`); with trust-proxy enabled,
  an entry the app cannot use refuses the boot, naming the rejected entry, rather than being dropped from the trusted set.
- A value this app cannot parse for `COOKIE_SECURE`, `HSTS_ENABLED`, `TRUST_PROXY_ENABLED`, `WEBHOOK_BLOCK_PRIVATE_ADDRESSES`,
  `WEBHOOK_ALLOW_HTTP`, `AUDIT_LOG_ENABLED`, `SECRET_KEY_ALLOW_WEAK` or `OIDC_ENABLED`, a `REMEMBER_ME_TTL_DAYS` outside 8-365, a
  `REQUEST_HEADERS_MAX_BYTES` outside 4096-65536, a `MAX_OPEN_CONNECTIONS` outside 100-100000, or an unusable `WEBHOOK_ALLOWED_PORTS`, `SESSION_IDLE_TIMEOUT` or
  `REMEMBER_ME_IDLE_TIMEOUT`, also refuses the boot, naming the key and the value — a typo in one of these no longer
  starts the instance silently on a posture you did not choose.
  Accepted spellings are `1`/`true`/`yes`/`on` and `0`/`false`/`no`/`off`; leaving a key unset still means its documented default.
- Keep `PROXY_HEADER=X-Real-IP`; the example proxies set it to the real client IP. The app's own default is `X-Forwarded-For`,
  which the edge rate limiters handle safely — they key on the **rightmost untrusted** hop, so a spoofed prefix cannot defeat
  them, and the app prints an operator note at boot when trust-proxy is on with that header. The per-client auth-attempt buckets
  key on that same hop. What stays client-controlled under `X-Forwarded-For` is fiber's `c.IP()`, which can return a
  client-supplied entry (mechanism: [`SECURITY_INVARIANTS.md`](SECURITY_INVARIANTS.md)); a header your proxy overwrites gives you
  spoof-proof values everywhere.

The example stacks below each use a dedicated internal subnet, give the proxy a fixed address on it (`ipv4_address`), and set `TRUSTED_PROXIES` to that one address (`/32`), not to the subnet: every container the app trusts can name any client address it likes, so a sidecar or another service added to the network would otherwise get a fresh sign-in budget per request and could point a calendar-feed subscribe URL at a host of its choosing. Automatic addresses come from an `ip_range` above the fixed ones, so no container can take the proxy's address while the proxy is down. If you adapt the stacks, keep the trusted set as small as the network design allows. If the sample subnet collides with your environment, change the subnet, its `ip_range`, the fixed addresses and `TRUSTED_PROXIES` together. Docker does not change an existing network in place: after replacing a running stack's compose file with one whose network differs, run `docker compose down` (without `-v`, which deletes the volumes) before `docker compose up -d`.

### What the public edge reveals

- **Proxy banners.** Caddy's `reverse_proxy` adds `Via: 1.1 Caddy`, and Caddy sends `Server: Caddy`. The Caddy examples remove both with a site-level `header { -Via -Server }`. Use the site-level form, not `header_down -Via` inside `reverse_proxy`: the latter does not remove the `Via` that Caddy adds itself. Nginx adds no `Via`, but sends its version in `Server` unless told not to: the Nginx examples set `server_tokens off;`, so the header reads `Server: nginx` with no version. Keep that line if you write your own config. Traefik adds no `Via` by default.
- **Hostnames are public.** Every certificate a public CA issues is logged in Certificate Transparency logs (searchable at crt.sh), so the hostname you give the instance is visible to anyone, even if nothing links to it. Ovumcy already asks search engines not to index it (`X-Robots-Tag` and `/robots.txt`), but that does not hide the name. If the name itself is sensitive, use a neutral hostname, or a wildcard certificate (`*.example.com`, which needs your CA's DNS-01 challenge) so the log shows only the parent domain.
- **`security.txt`.** If you want researchers to be able to report a problem with your instance, publish `/.well-known/security.txt` ([RFC 9116](https://www.rfc-editor.org/rfc/rfc9116)) from the proxy with your own `Contact:` and an `Expires:` date you will renew. Ovumcy does not ship one, because only you know the contact and the date. In Caddy, a `respond /.well-known/security.txt` directive (or a `file_server` scoped to that path) placed before `reverse_proxy` serves it. Vulnerabilities in Ovumcy itself go to the project, as [SECURITY.md](../SECURITY.md) describes.

## Reverse Proxy Examples

Use one of the example stacks as the supported public deployment path:

- Caddy, SQLite baseline:
  - Compose stack: [docs/examples/reverse-proxy/caddy/docker-compose.yml](examples/reverse-proxy/caddy/docker-compose.yml)
  - Proxy config: [docs/examples/reverse-proxy/caddy/Caddyfile](examples/reverse-proxy/caddy/Caddyfile)
- Nginx, SQLite baseline:
  - Compose stack: [docs/examples/reverse-proxy/nginx/docker-compose.yml](examples/reverse-proxy/nginx/docker-compose.yml)
  - Proxy config: [docs/examples/reverse-proxy/nginx/nginx.conf](examples/reverse-proxy/nginx/nginx.conf)
- Traefik, SQLite baseline:
  - Compose stack: [docs/examples/reverse-proxy/traefik/docker-compose.yml](examples/reverse-proxy/traefik/docker-compose.yml)
  - Proxy config: [docs/examples/reverse-proxy/traefik/traefik.yml](examples/reverse-proxy/traefik/traefik.yml) (static) and [docs/examples/reverse-proxy/traefik/dynamic.yml](examples/reverse-proxy/traefik/dynamic.yml) (router and upstream)
- Caddy, Postgres advanced path:
  - Compose stack: [docs/examples/reverse-proxy/caddy-postgres/docker-compose.yml](examples/reverse-proxy/caddy-postgres/docker-compose.yml)
  - Env template: [docs/examples/reverse-proxy/caddy-postgres/.env.example](examples/reverse-proxy/caddy-postgres/.env.example)
  - Proxy config: [docs/examples/reverse-proxy/caddy-postgres/Caddyfile](examples/reverse-proxy/caddy-postgres/Caddyfile)
- Nginx, Postgres advanced path:
  - Compose stack: [docs/examples/reverse-proxy/nginx-postgres/docker-compose.yml](examples/reverse-proxy/nginx-postgres/docker-compose.yml)
  - Env template: [docs/examples/reverse-proxy/nginx-postgres/.env.example](examples/reverse-proxy/nginx-postgres/.env.example)
  - Proxy config: [docs/examples/reverse-proxy/nginx-postgres/nginx.conf](examples/reverse-proxy/nginx-postgres/nginx.conf)
- Traefik, Postgres advanced path:
  - Compose stack: [docs/examples/reverse-proxy/traefik-postgres/docker-compose.yml](examples/reverse-proxy/traefik-postgres/docker-compose.yml)
  - Env template: [docs/examples/reverse-proxy/traefik-postgres/.env.example](examples/reverse-proxy/traefik-postgres/.env.example)
  - Proxy config: [docs/examples/reverse-proxy/traefik-postgres/traefik.yml](examples/reverse-proxy/traefik-postgres/traefik.yml) (static) and [docs/examples/reverse-proxy/traefik-postgres/dynamic.yml](examples/reverse-proxy/traefik-postgres/dynamic.yml) (router and upstream)

The examples assume:

- the public hostname is `ovumcy.example.com`;
- the application secret is in `./secrets/ovumcy_secret_key` next to the example `docker-compose.yml` (below), and a local `.env` there holds the rest of your settings;
- the `ovumcy` service stays on a private Docker network and is not reachable directly from the host network;
- public traffic reaches only the reverse proxy.

The repository root `docker-compose.yml` and every example stack read the application secret from a file: a top-level `secrets:` block mounts `./secrets/ovumcy_secret_key` read-only at `/run/secrets/ovumcy_secret_key`, and `SECRET_KEY_FILE` points there. A value passed as an environment variable is shown in clear text by `docker inspect` to anyone who can reach the Docker daemon; a file is not. With the file missing, Docker Engine on Linux makes `docker compose up` stop with an error. Docker Desktop instead creates a directory at that path and starts the app, which finds no readable key, exits and restart-loops (`docker compose ps` shows it restarting, never healthy): it still fails closed, but it looks like a crash, not a missing file. The recovery is the same for an empty or directory-shaped key: stop the stack, remove the directory (`rmdir secrets/ovumcy_secret_key`), create the file as below, and start again. Create the file once, before the first start.

**Upgrading a stack, or the root compose file, that already runs with `SECRET_KEY` in `.env`: put that same key in the file, never a new one.** (Or delete the `secrets:` blocks to keep passing it in `.env`.) The file is only another way to pass the instance key. A freshly generated key goes unnoticed while `SECRET_KEY` stays in `.env`, which takes precedence, and replaces the instance key the moment you remove it, with the consequences listed under [Secret Handling and Rotation](#secret-handling-and-rotation).

When both are set and hold different keys, the app starts with `SECRET_KEY` and logs a warning at boot: it says that `SECRET_KEY` is in use, that `SECRET_KEY_FILE` is ignored, and that removing `SECRET_KEY` switches the instance to the file's key, which ends every session and leaves the TOTP secrets and webhook URLs sealed under the current key unreadable. The warning never prints either key, any part of one, or a digest of one. Equal keys, or only one source set, log nothing extra.

```sh
mkdir -p -m 700 secrets
# A new instance: a new key
[ -e secrets/ovumcy_secret_key ] || (umask 077 && openssl rand -hex 32 > secrets/ovumcy_secret_key)
# An existing instance: its current key instead, copied from .env without quotes
# (umask 077 && printf '%s\n' '<your current SECRET_KEY>' > secrets/ovumcy_secret_key)
sudo chown 10001:10001 secrets/ovumcy_secret_key   # the image's user must be able to read it
```

**Rootless Docker or Podman: replace the `sudo chown` line.** There, uid `10001` inside the container is not uid `10001` on the host: your user namespace maps it to the host uid `<start> + 10000`, where `<start>` is the second field of your line in `/etc/subuid` (and `/etc/subgid` for the group). A file chowned to host uid `10001` belongs to nobody the container knows, and the app refuses to start because it cannot read its key. Give the file to the mapped id instead:

```sh
# Podman: run chown inside your user namespace, which does the mapping for you
podman unshare chown 10001:10001 secrets/ovumcy_secret_key
# Rootless Docker: chown to the mapped host ids yourself (needs a subordinate range of more than 10000 ids)
sub_uid=$(awk -F: -v u="$(id -un)" -v n="$(id -u)" '$1 == u || $1 == n { print $2; exit }' /etc/subuid)
sub_gid=$(awk -F: -v u="$(id -un)" -v n="$(id -u)" '$1 == u || $1 == n { print $2; exit }' /etc/subgid)
: "${sub_uid:?no /etc/subuid entry for $(id -un)}" "${sub_gid:?no /etc/subgid entry for $(id -un)}"
sudo chown "$((sub_uid + 10000)):$((sub_gid + 10000))" secrets/ovumcy_secret_key
```

Rootful Docker with `userns-remap` in `daemon.json` maps ids the same way, but from the remap user's line (`dockremap` by default), not yours: put that name in place of `$(id -un)` and drop the `$(id -u)` match.

Check it from inside a container running as the app's uid before the first start. The command prints `readable` only if uid `10001` can read the key:

```sh
docker run --rm --user 10001:10001 -v "$PWD/secrets:/s:ro" busybox:stable sh -c 'test -r /s/ovumcy_secret_key && echo readable'
# Podman; the z option relabels the directory for SELinux, which otherwise denies the read whatever the owner
podman run --rm --user 10001:10001 -v "$PWD/secrets:/s:ro,z" docker.io/library/busybox:stable sh -c 'test -r /s/ovumcy_secret_key && echo readable'
```

A `Permission denied` means the ownership is still wrong, or, under Podman on an SELinux host without the `z` option, that the label is.

Back the file up as you would `SECRET_KEY` itself ([Secret Handling and Rotation](#secret-handling-and-rotation)); after the `chown`, reading it needs `sudo` (under Podman, `podman unshare cat secrets/ovumcy_secret_key`). To pass the secret as `SECRET_KEY` in `.env` instead, delete the service's `secrets:` entry and the top-level `secrets:` block: `SECRET_KEY` takes precedence over the file when both are set. `DATABASE_URL_FILE` and `OIDC_CLIENT_SECRET_FILE` read a file the same way, for a database URL or OIDC client secret you mount yourself.

#### Key file permissions

Whoever can read the key file can decrypt the two-factor secrets in a copy of your database. When the file `SECRET_KEY_FILE` names can be read or changed by anyone but its owner, the server still starts, and the last line of the start-up log is a `WARNING` that gives the file's mode and the commands that fix it. `ovumcy notify` prints the same warning. On Linux with Docker Compose, run them in the folder of the compose file:

```sh
sudo chown 10001:10001 secrets/ovumcy_secret_key
sudo chmod 400 secrets/ovumcy_secret_key
```

Under rootless Docker, `userns-remap` or Podman the owner is another one: use the `chown` given [above](#reverse-proxy-examples) for them instead. Without a container, run `chmod 600` on the file as the user the app runs as. Docker Swarm and Kubernetes create the file as root, so the mode alone would lock the app out. In Swarm set `uid: "10001"` together with `mode: 0400` on the service secret. In Kubernetes set `fsGroup: 10001` in the pod's security context together with `defaultMode: 0400` on the secret volume; the file then has mode `0440` with the app's own group, which is safe, and the warning stays. If someone you do not trust could have opened the file, rotate the key as well ([Secret Handling and Rotation](#secret-handling-and-rotation)). The app does not check the file's mode when it runs directly on Windows.

**Docker Desktop logs this warning on every start, and a compose `mode:` does not remove it.** The file-based secret is a plain bind mount of your host file, so the container sees the host file's own owner and mode; the `uid`, `gid` and `mode` fields of a service secret apply to Swarm secrets only and are ignored here (a throwaway project with `mode: 0400` and `uid: "10001"` still showed `777 0:0` on Docker Desktop). Docker Desktop presents a file shared from a Windows host as mode `0777` (a file with `chmod 600` there showed the same), and the app warns about any key file readable by other users. On such a host the warning is expected, and the other users it names are processes inside the Docker Desktop VM, not accounts on your machine. The remedy is to protect the file where it lives: keep `secrets/` at mode `700` and the file at `600` on a Linux host (the commands above), or on Windows keep the folder out of shared locations. Do not rely on `mode: 0400` in the compose file.

Prefer the Caddy stack if you want automatic certificate management. Use the Nginx stack if you already manage TLS certificates yourself and can mount them into `./certs/fullchain.pem` and `./certs/privkey.pem`. Its nginx reads the key as root with every capability dropped except the four it needs, so without `DAC_OVERRIDE` it cannot read a key that root does not own: a key owned by your own login and readable only by you stops the proxy at start (`Permission denied` in `docker compose logs nginx`). Give the key to root rather than opening it to everyone: `sudo chown 0:0 certs/privkey.pem && sudo chmod 600 certs/privkey.pem`. Under rootless Docker your login is root inside the container, so a key you own already works. Use the Traefik stack if Traefik is the proxy you already know: it obtains certificates from Let's Encrypt over the TLS-ALPN challenge, so port 443 must be reachable from the internet, and before the first start you set your own address in `traefik.yml` (`certificatesResolvers.letsencrypt.acme.email`) and the hostname in `dynamic.yml`. That stack routes from a file, mounts no Docker socket, and runs with Traefik's dashboard, API and access log off. All three stacks also serve HTTP/3, which runs over UDP: they publish `443/udp` next to `443/tcp`, so open both in your firewall. If you leave UDP closed nothing breaks, because browsers fall back to HTTP/2; to turn HTTP/3 off, remove the `443:443/udp` line (and, for Caddy, put `servers { protocols h1 h2 }` in a global options block at the top of the Caddyfile; for Nginx, the two `quic` listeners and the `Alt-Svc` header; for Traefik, `http3: {}`). Whatever the protocol, the proxy still discards a client-sent `X-Real-IP` or `X-Forwarded-For`.
Choose the SQLite baseline variants when you want the simplest public deployment. Choose the Postgres variants when you want the same proxy-only public exposure model with Postgres as the runtime engine.

### Container hardening and resource limits

The example stacks harden every container, not only the app:

- **All containers** run with `no-new-privileges`, drop every Linux capability and add back only the ones named in the file, and have a read-only root filesystem with a `tmpfs` for scratch space. The app runs as uid `10001` with no capability at all. Caddy and Traefik keep only `NET_BIND_SERVICE`, to bind ports 80 and 443. Nginx also keeps `CHOWN`, `SETUID` and `SETGID`, which its master process needs to start its workers as the `nginx` user. Postgres keeps `CHOWN`, `DAC_OVERRIDE`, `FOWNER`, `SETUID` and `SETGID`, which its entrypoint needs to hand the data directory to the `postgres` user before it drops root.
- **Resource ceilings** (`mem_limit`, `pids_limit`, `cpus`) keep a flood of requests, or a runaway process, inside its container instead of exhausting a NAS or VPS it shares with other workloads. The app gets 512 MiB, 256 processes and one CPU; Postgres 1 GiB; the proxy 256 MiB. They are sized for a household instance. If `docker compose ps` shows a container restarting, or `docker inspect` reports `"OOMKilled": true` for it, raise its limit rather than removing it.
- **Stopping** (`docker compose stop`, `down`, or an update) takes no new connection, answers the requests already open and then closes the database. It waits at most 9.5 seconds; a request that needs longer is cut off, its unfinished save is rolled back, and the log says so. That fits the ten seconds Docker gives a container by default, so keep `stop_grace_period` at ten seconds or more if you set it.

The root `docker-compose.yml` carries the same limits as commented lines; uncomment and size them for your host.

#### Open connections

The app holds at most 1000 client connections at once. A browser opens about six, so a household does not come near that. Past the limit a new connection gets `503` and is closed, the ones already open are served, and the log says so at most once a minute (`connections refused:`).

The limit is about the memory a client that has not signed in can take. The app sets memory aside for a request's body as soon as its headers arrive, so a client that has not signed in can make one connection hold about 270 KB by announcing an upload and not sending it. Measured in a container limited to 512 MiB: 1000 such connections brought the app to about 330 MB, and 2500, which only an unlimited server accepts, got it killed.

- `MAX_OPEN_CONNECTIONS` changes the limit, from `100` to `100000`. Allow about 300 KB of memory for each connection on top of the app's own 60 MB, more if you raised `REQUEST_HEADERS_MAX_BYTES`. With less than 512 MiB, lower it.
- A restore by a signed-in account may take 16 MiB instead. The server takes two large ones at a time, one per account, and refuses a further one with `429` ([Size limits](export.md#size-limits)), so stalled restores do not add up. Two accounts that keep stalling theirs can still keep everyone else's large restores waiting; that is one more reason not to open registration to strangers (`REGISTRATION_MODE=open`).
- The limit counts all clients together. One client that holds every place keeps new visitors out for as long as it does; a stalled request loses its place after 30 seconds, an idle connection after 120. If the server is open to the internet, set a per-address connection limit in the reverse proxy (`limit_conn` in nginx, `inFlightReq` in Traefik) or the firewall: behind a proxy the app sees every connection come from the proxy.

**Log retention is bounded; size it for your instance.** Every service in the shipped compose files uses the `json-file` driver with `max-size: 10m` and `max-file: 5`, so about 50 MB per container is kept and older lines are dropped. The lines an incident review needs ([Incident Response](incident-response.md#triage)) are only as old as that window. Raise the limits in your own compose file if you must be able to look back further (a log that rotates away in a day cannot answer a question a week later). A container started with plain `docker run` has no such limit unless you set one or the daemon does:

```yaml
services:
  ovumcy:
    logging:
      driver: json-file
      options:
        max-size: "20m"
        max-file: "10"
```

Or ship them off the host to a store you trust (journald with `Storage=persistent`, a syslog server) and keep the retention there. Either way the lines carry `user_id` once the audit stream is on, so give the copy the same access control as the database ([docs/security/logging.md](security/logging.md)).

## Official Local/Private Postgres Stack

If you want advanced self-hosted Postgres without building your own compose stack from scratch, use the bundled local/private example:

- Compose stack: [docs/examples/postgres/docker-compose.yml](examples/postgres/docker-compose.yml)
- Env template: [docs/examples/postgres/.env.example](examples/postgres/.env.example)

This path is intentionally narrow:

- it stays self-hosted and local/private;
- it publishes `http://localhost:8080` directly;
- it does not include HTTPS termination or a reverse proxy;
- it is meant to give advanced operators an official `ovumcy + postgres` runtime without mixing in public-internet proxy concerns.

Startup flow:

1. Copy the example `docker-compose.yml` and `.env.example` into a dedicated deployment directory.
2. Rename `.env.example` to `.env`.
3. Create the application secret file `./secrets/ovumcy_secret_key` exactly as for the [reverse proxy examples](#reverse-proxy-examples) (or pass `SECRET_KEY` in `.env` instead, as described there), and set `POSTGRES_PASSWORD`. The template leaves it empty and the stack refuses to start until you set it, so no copied placeholder can become the database password. The password is placed unescaped into the `DATABASE_URL` the example stacks build (`postgres://user:password@postgres:5432/db`), so use only URL-safe characters — letters, digits, `-`, `_`, `.`, `~`; for example `openssl rand -hex 24`. A `@`, `:`, `/`, `?`, `#` or `%` in it breaks the URL and the app fails to connect. If you must keep such a character, edit the `DATABASE_URL` line in the compose file itself, with the password percent-encoded: the postgres stacks build that value in their own `environment:` block and load no `env_file`, so a `DATABASE_URL` set in `.env` is never read.
4. Start the stack with `docker compose up -d`.
5. Confirm `docker compose ps` shows both `postgres` and `ovumcy` healthy.
6. Confirm `curl -fsS http://127.0.0.1:8080/healthz` succeeds.

This bundled stack is the recommended first step when you want Postgres but do not yet need a public reverse-proxy deployment path.

## Official Public Postgres Reverse-Proxy Stacks

If you want public self-hosted HTTPS and Postgres together, use one of the dedicated Postgres reverse-proxy stacks instead of splicing Postgres into the baseline proxy examples yourself:

- Caddy + Postgres: [docs/examples/reverse-proxy/caddy-postgres/docker-compose.yml](examples/reverse-proxy/caddy-postgres/docker-compose.yml)
- Nginx + Postgres: [docs/examples/reverse-proxy/nginx-postgres/docker-compose.yml](examples/reverse-proxy/nginx-postgres/docker-compose.yml)
- Traefik + Postgres: [docs/examples/reverse-proxy/traefik-postgres/docker-compose.yml](examples/reverse-proxy/traefik-postgres/docker-compose.yml)

These stacks follow the same [Reverse Proxy and HTTPS Contract](#reverse-proxy-and-https-contract) as the SQLite examples above, with `DB_DRIVER=postgres` and `DATABASE_URL` already wired and the proxy subnet already aligned with `TRUSTED_PROXIES`.

Use them when you need both:

- advanced self-hosted Postgres as the runtime engine;
- the preferred public self-hosted proxy-only exposure model.

They take the same `POSTGRES_PASSWORD` as the local stack above: empty in the template, refused until set, URL-safe characters only.

### TLS between the app and Postgres

The bundled Postgres stacks connect with `sslmode=disable`. That is deliberate and safe only because of where the traffic runs: between two containers on the stack's own Docker network, on one host, with the database port published nowhere. Nothing on the wire leaves that host, and the containers on that network are the ones the compose file declares.

Turn TLS on as soon as the database is anywhere else — another host, a managed Postgres service, or a network shared with containers you do not control. Then the connection carries the database password and every health record in transit, and it must be encrypted and the server verified:

- Use `sslmode=verify-full` (encrypts and checks that the certificate belongs to the host name in the URL). `sslmode=require` encrypts but accepts any certificate, so an attacker in the path can still read the traffic.
- Mount the CA certificate that signed the database server's certificate read-only into the app container and name it with `sslrootcert`, for example `postgres://ovumcy:PASSWORD@db.internal.example:5432/ovumcy?sslmode=verify-full&sslrootcert=/run/certs/postgres-ca.crt`. A managed service documents which CA to use.
- Pass that URL through `DATABASE_URL_FILE` rather than `DATABASE_URL`, so the password does not show in `docker inspect`. The bundled stacks build `DATABASE_URL` for their own `postgres` service; a stack pointed at an outside database is your own compose file, where you set `DATABASE_URL_FILE` and drop the bundled `postgres` service.

## Using an Existing Traefik

If you already run Traefik with the docker provider, do not start a second proxy: take the `ovumcy` service from the [Traefik example stack](examples/reverse-proxy/traefik/docker-compose.yml) (leave the `traefik` service, `traefik.yml`, `dynamic.yml` and the stack's own `internal` network behind), attach it to the network your Traefik routes on, and describe the route with labels:

```yaml
services:
  ovumcy:
    # ... the ovumcy service of the Traefik example stack, with these changes:
    environment:
      TRUSTED_PROXIES: 192.0.2.10   # placeholder: your Traefik's own address on the network below
    networks:
      - proxy
    labels:
      - traefik.enable=true
      - traefik.docker.network=proxy
      - traefik.http.routers.ovumcy.rule=Host(`ovumcy.example.com`)
      - traefik.http.routers.ovumcy.entrypoints=websecure
      - traefik.http.routers.ovumcy.tls.certresolver=letsencrypt
      - traefik.http.services.ovumcy.loadbalancer.server.port=8080
      - traefik.http.routers.ovumcy-readiness.rule=Host(`ovumcy.example.com`) && PathRegexp(`(?i)/readyz/*$$`)
      - traefik.http.routers.ovumcy-readiness.priority=1000
      - traefik.http.routers.ovumcy-readiness.entrypoints=websecure
      - traefik.http.routers.ovumcy-readiness.tls.certresolver=letsencrypt
      - traefik.http.routers.ovumcy-readiness.service=ovumcy
      - traefik.http.routers.ovumcy-readiness.middlewares=ovumcy-loopback
      - traefik.http.middlewares.ovumcy-loopback.ipallowlist.sourcerange=127.0.0.1/32

networks:
  proxy:
    external: true
```

`proxy`, `websecure` and `letsencrypt` stand for the network, the HTTPS entry point and the certificate resolver your own Traefik already defines. Keep the rest of the service as the example has it — `COOKIE_SECURE`, `TRUST_PROXY_ENABLED`, `PROXY_HEADER=X-Real-IP`, the volumes, no published port. The `ovumcy-readiness` labels keep `/readyz` off the public edge, as `dynamic.yml` does in the example stack; `$$` is how compose writes a literal `$`.

- `TRUSTED_PROXIES` must name the address Traefik's requests arrive from, which here is Traefik's own address on the shared network. Give Traefik a fixed one there (`ipv4_address` on its service) and trust exactly that address; `docker network inspect proxy` shows each container's address and the network's `Subnet`. Trust the whole subnet only when Traefik and Ovumcy are the only containers on that network: every container on a trusted network can reach the app directly and name any client address it likes. What goes wrong when the value does not match, and the bridge-gateway case for a Traefik running on the host, are under [Common Operator Scenarios](#common-operator-scenarios).
- Attach no `headers` middleware to this router: the app sets its own `Strict-Transport-Security`, `Content-Security-Policy` and the other security headers, and a second copy from the proxy competes with them. It compresses its own responses as well.
- Leave `forwardedHeaders.insecure` off on the entry point, and list in `forwardedHeaders.trustedIPs` only a load balancer you run in front of Traefik. In that default state Traefik discards the `X-Real-IP` and `X-Forwarded-*` headers a client sends and writes its own; with `insecure` on, a client chooses the address the app sees.

## Health Checks by Deployment Mode

The app exposes two probes, and they answer different questions:

| Probe | Answers | Touches the database | Fails when |
| --- | --- | --- | --- |
| `GET /healthz` | Is the process alive? | No | The process is gone or wedged |
| `GET /readyz` | Can it actually serve requests? | Yes — one trivial query | Storage does not answer within one second |

`/healthz` deliberately never queries the database. That is what makes it safe as the container health check: a database that is slow for ten seconds, or a Postgres container restarting under the app, must not turn into a killed and restarted app container. It also means `/healthz` alone cannot tell you the app is *working* — it stays green with storage completely gone, which is exactly the case `/readyz` exists to catch.

`/readyz` runs one trivial query against the configured engine and answers `200` when it succeeds, `503` when it does not. Both responses are a fixed one-word JSON status — `{"status":"ok"}` and `{"status":"unavailable"}` — and neither reveals the engine, the database path, or the error. Reach for it when the container is healthy but the app is misbehaving, and use it as the drain signal in front of a load balancer on the private network — the bundled proxy examples keep it off the public edge. Each probe has its own per-client budget at the `/api` catch-all's numbers (`RATE_LIMIT_API_MAX` per `RATE_LIMIT_API_WINDOW`); a load balancer that probes faster than that from one address gets `429`.

The probe is bounded at **one second**, and it reports the same `503` whether storage is gone or merely too busy to answer in time — it deliberately cannot tell you which. Read a `503` on a container that is otherwise healthy as *"the app cannot serve right now"*, and check load before you go looking at the volume. On the SQLite baseline a handful of clients saving days at the same moment is enough to make the probe flap while ordinary requests still succeed, slowly (see [Concurrency on the SQLite baseline](#concurrency-on-the-sqlite-baseline)). The distinguishing signal is elsewhere: if requests are still completing — check the request log for `200`s with multi-second latencies — the storage layer is present and the answer is contention, not an outage.

The runtime image ships both as built-in subcommands, `ovumcy healthcheck` and `ovumcy readycheck`. Each sends an HTTP request to the server's own listener (`127.0.0.1:$PORT`, or `LISTEN_ADDRESS` when it names a specific address) and exits non-zero on failure, so the scratch-based container image needs no external HTTP client (no `curl`, no `wget`). Docker invokes `ovumcy healthcheck` automatically per the `HEALTHCHECK` directive baked into the image; `ovumcy readycheck` is yours to run on demand. The `HEALTHCHECK` directive is intentionally left on the liveness probe — do not repoint it at `/readyz` unless you actively want a database outage to restart the container.

Use the health check that matches your deployment path:

- Public reverse-proxy stack:
  - `docker compose ps` should show `ovumcy` as healthy;
  - `curl -fsS https://your-domain.example/healthz` should succeed through the proxy;
  - `docker compose exec ovumcy /app/ovumcy readycheck` should exit `0` — a failure here with a healthy container means the app is up but its storage is not. The bundled proxy examples answer `/readyz` from the public edge with a refusal: it reports the storage layer's state, which only the operator needs.
- Local/private base compose path:
  - `docker compose ps` should show the container healthy;
  - `curl -fsS http://127.0.0.1:8080/healthz` should succeed on the host;
  - `curl -fsS http://127.0.0.1:8080/readyz` should succeed on the host.
- Direct container probe (no host port published):
  - `docker compose exec ovumcy /app/ovumcy healthcheck` should exit `0`;
  - `docker compose exec ovumcy /app/ovumcy readycheck` should exit `0`.

  Run these from the directory holding your `docker-compose.yml`; `ovumcy` is the compose service name, which every official stack shares. Only the root `docker-compose.yml` also pins `container_name: ovumcy`, so a bare `docker exec ovumcy` would not find the container in the example stacks.

### Running the operator CLI against the container

Every command below that changes state (`users create|delete|set-email`, `reset-password`, `webhook set`, `link-oidc-identity`, `reencrypt-fields`, `repair symptom-names --apply`, and a `notify` pass that delivered or failed something) also writes one row to the database's operator journal, recording the command, the account id it addressed, whether it succeeded, was refused or failed, and the names of its options, never an address, password or URL. The next server start prints one `operator action:` line per new row (see [logging policy](security/logging.md)), so an action taken from a shell is visible in the server's own log. If the journal row cannot be written, the command exits non-zero after printing what it did. If the database does not answer the lookup of the account a command addresses, the command changes nothing and exits non-zero; `users create`, which looks up the account it has just created, exits non-zero too and says that its row names no account. `ovumcy repair` on a database that has not yet applied migration 054 runs unrecorded and says so. Restoring a backup rolls the journal back to the backup along with everything else, so after a restore the journal does not show actions taken after it.

The runtime image is shell-free, so the operator subcommands are reached through `docker compose exec` on the binary itself. The probes above take no input and run as shown. `setup-code` prints the code of the first sign-up and changes nothing. The account subcommands (`users create`, `reset-password`) ask for a password, and how you invoke them decides how they read it:

```bash
# Interactive: prompts twice with echo disabled.
docker compose exec ovumcy /app/ovumcy reset-password owner@example.com

# Scripted: the password is the first line of stdin. Never pass it in the
# command line or an environment variable — both are visible to other
# processes and land in shell history. -T turns off the pseudo-terminal
# that compose allocates by default, so the piped line is read as stdin.
printf '%s\n' "$NEW_PASSWORD" | docker compose exec -T ovumcy /app/ovumcy reset-password owner@example.com
```

Use the scripted form when you need to recover several accounts at once — for example after a `SECRET_KEY` rotation without the old key, for the 2FA-enabled owners who cannot sign in with a password (a forgotten one, or an OIDC-only account, which needs `--full`).

**Recovering a compromised account: use `--full`.** The plain `reset-password` replaces the password and signs every device out, but leaves the account's two-factor enrollment, its recovery code, its linked OIDC identities and its webhook endpoint in place — whoever took the account over may have enrolled or linked one of them, or pointed the reminders at an endpoint of their own. `reset-password --full owner@example.com` (or `--id <id> --full`) clears all four in the same write that resets the password and revokes the sessions; the webhook is withdrawn, URL included, not just switched off. The owner signs in with the new password, sets their own, and receives a fresh recovery code; two-factor sign-in, any OIDC identity and the webhook are re-added from Settings. Under `OIDC_LOGIN_MODE=oidc_only` the account has no way to sign in after `--full` until you link its identity again with `ovumcy link-oidc-identity`.

**`reset-password`, `users create`, `users delete`, `users set-email`, `webhook set` and `link-oidc-identity` need the server's own restore fence.** Each confirms and advances the same fence the server uses before its write is allowed to happen, and `notify` checks the fence before it sends. Run them inside the container, where `CALENDAR_FEED_FENCE_PATH` and the mounted `ovumcy_fence` volume are the server's own — `docker compose exec` on the running container, or `docker compose run --rm ovumcy /app/ovumcy ...` with the same volumes when it is not up. From a host shell that cannot see that file they refuse and change nothing, naming the variable and what to run instead; an instance that has never started with a fence configured is refused too, because there is nothing yet to advance. See [Calendar Feed Restore Fence](#calendar-feed-restore-fence).

Every subcommand above except `ovumcy reencrypt-fields` and `ovumcy setup-code` applies any pending migrations first, exactly as the server does, so none of them runs on a database a migration is refusing. Run them from the same release as the server: a newer one migrates the database under the older server, which then cannot restart, and `webhook set` from v3.1.0 or later stores the address in a form that v3.0.1 and older cannot read, so that owner's reminders stop. `ovumcy reencrypt-fields` refuses to run while a migration is pending and applies none, because an older server that still runs on the database could not restart afterwards. `ovumcy setup-code` refuses the same way. `ovumcy repair` exists for a database that a migration refuses and opens it without applying anything. It is also the subcommand you are most likely to reach with `docker compose run --rm` rather than `docker compose exec`, because the container it would attach to is usually down when you need it. See [Duplicate rows that refuse a migration](#duplicate-rows-that-refuse-a-migration).

On SQLite every subcommand except `ovumcy users create` refuses a `DB_PATH` with no file behind it and creates nothing there; `users create` may run before the server's first start. A word that is no subcommand does not run anything beside a running server: ovumcy says so and exits. Where no server is listening it starts one, as it always has, and warns that the word was ignored; `ovumcy --help` lists the subcommands.

For the public reverse-proxy stacks, do not treat a missing host-level `127.0.0.1:8080` listener as a problem. In the preferred deployment model, that port is intentionally not published to the host at all.

## Concurrency on the SQLite Baseline

The SQLite baseline is sized for a household, and it has a ceiling worth knowing before you meet it. SQLite allows one writer at a time. Reads scale fine — eight clients browsing the dashboard, calendar, stats and exports at once stay in the tens of milliseconds — but **concurrent writers serialize**, and each waits for the ones before it. From v3.1.0 they queue in the server process, first come, first served; in older releases a waiting writer polled the lock and could lose it to a newer one again and again.

Measured 2026-07-28 on the release image current that day (v1.9.2, tagged 2026-07-24) — mixed traffic with 40% day saves, per-request latency for `PUT /api/v1/days/{date}`. The numbers are a dated drill, not a guarantee; re-run them before sizing on a different host or a later release:

| Clients writing at once | Median save | 95th percentile |
| --- | --- | --- |
| 1 | 8 ms | 11 ms |
| 2 | 10 ms | 20 ms |
| 4 | 13 ms | 4.9 s |
| 8 | 5.0 s | 25 s |

Nothing breaks — there is no crash, no memory growth, no corruption, and the container keeps reporting healthy. Requests queue. What an operator sees is saves that take seconds, and `/readyz` flapping to `503` while ordinary pages still load.

On the 3.1.0 code, measured 2026-12-26 on a desktop computer with the same share of saves and 400 days per account, eight clients saved with a median of 3 ms and a 95th percentile of 14 ms, and 24 clients with a median of 0.5 seconds. Times on a small server will be longer.

So: one or two people saving entries at the same moment is comfortable. On releases before v3.1.0, four is the knee. If your instance regularly has more writers than that — several household members each on a phone and a laptop, or a scripted importer running alongside normal use — move to the Postgres path below. The same traffic at 24 concurrent clients stays at a 57 ms median save with no readiness flapping, because Postgres does not serialize writers.

The length of a history counts too, because a day save reads the account's whole history under the lock. Measured 2026-12-26 on the 3.1.0 code, before its release, on one desktop computer, next to an account with 19 900 days (54 years of daily entries):

| Saves of the long account at once | Its own saves | Another account's save meanwhile |
| --- | --- | --- |
| 1 | 1.1 to 2.6 s | about 1 s |
| 8 | all stored, the last after 11 s | 1 to 2 s |
| 40 | all stored, the last after 51 s | 1 to 2 s |
| 60 | 40 stored, 20 refused with a `503` after 60 s | 1 to 2.5 s |

Signing in, signing out and signing up beside twenty such saves took about one second too. With 3 000 days in the long account, one of its saves takes 0.2 seconds, and another account waits 0.1 seconds even beside sixty.

The other account waits for the write in progress and not for the whole pile, because every write takes turns in the server process: the day saves of one account hold one place in the queue, however many of them wait, and a write that gets no turn within the request's 60 seconds ends as a `503`. A single write can still be long: a restore near the day limit holds the lock for up to about twenty seconds. On Postgres the lock is the account's own.

This is a property of the storage engine, not a tuning knob: raising the connection pool does not help, since the constraint is the single write lock rather than the number of connections.

## Secret Handling and Rotation

Treat the application secret as part of the deployment identity, whether you pass it via `SECRET_KEY` or `SECRET_KEY_FILE`.

- The compose files default to `SECRET_KEY_FILE=/run/secrets/ovumcy_secret_key`, fed from `./secrets/ovumcy_secret_key`; the file must be readable by uid `10001`. `SECRET_KEY_FILE` should point to a readable path inside the running process or container. Trailing newlines are trimmed, but the secret still needs at least 32 bytes and must not be a placeholder. Bytes, not characters: a letter outside ASCII counts as two or more. Save the file as UTF-8 without a byte-order mark. A UTF-16 file (the PowerShell 5.1 `>` redirect default, with or without a mark) is read as raw bytes and passes the floor at half its text length. Under 32 characters of text a new server refuses it, and one that has already run logs a warning; re-saving such a file changes the key, so plan that as a rotation.
- `SECRET_KEY` takes precedence if both secret sources are configured.
- When a file named by one of the `*_FILE` secret settings (`SECRET_KEY_FILE`, `SECRET_KEY_PREVIOUS_FILE`, `DATABASE_URL_FILE`, `OIDC_CLIENT_SECRET_FILE`) cannot be read, the start is refused. The error names the setting and the reason (no such file, no permission), not the value of the setting: compare the path in your configuration with the one mounted.
- `DATABASE_URL_FILE` and `OIDC_CLIENT_SECRET_FILE` follow the identical pattern — a readable in-container path, trailing whitespace trimmed, the plain variable winning silently if both are set — for the Postgres DSN and the OIDC client secret respectively. Each file is opened only when it is consumed — `DATABASE_URL_FILE` under `DB_DRIVER=postgres`, `OIDC_CLIENT_SECRET_FILE` when OIDC is enabled — so a dangling path on an instance that does not use it is ignored rather than refused. This is the Docker Swarm/Compose secrets route for a runtime image that ships without a shell, so there is no `sh -c 'export X=$(cat …)'` workaround available.
- Store the underlying secret privately and back it up separately from the SQLite archive.
- Rotating the application secret invalidates existing sealed cookies and active sign-ins. Stored two-factor secrets and webhook addresses survive it when you follow [the steps below](#rotating-the-key-without-losing-stored-fields).
- Restoring SQLite data with a different application secret is valid, but users should expect a fresh sign-in and new sealed-cookie state. Set the backup's key in `SECRET_KEY_PREVIOUS` for that start, or its encrypted fields stay unreadable.
- Do not paste the application secret, backup archives, or certificate material into issue trackers, chat logs, or shared shell history.

### Rotating the key without losing stored fields

The database holds three kinds of encrypted field: two-factor secrets, webhook addresses, and the logout hint of a provider sign-in. Each names the key that sealed it, and the server can read them under the old key while you move them to the new one. Sessions, sealed cookies and calendar feeds still end at a rotation, whatever you do here.

1. **Back up** the database, and keep the current key with that backup.
2. **Set both keys.** Put the current key in `SECRET_KEY_PREVIOUS`, then write the new one (`openssl rand -hex 32`) where the current one was. With the bundled stacks, add a line `SECRET_KEY_PREVIOUS='<the old key>'` to `.env`; it shows in `docker inspect` until step 5. To keep it in a file instead, mount that file as a second secret and name its path in the container in `SECRET_KEY_PREVIOUS_FILE`, with the owner and mode described in [Key file permissions](#key-file-permissions). Set one of the two, not both. If the log warns that the key file has a byte-order mark, do not type the old key anywhere: keep that file unchanged and name it in `SECRET_KEY_PREVIOUS_FILE`, because the mark is part of the key. A separately scheduled `ovumcy notify` needs both keys too.
3. **Restart** with `docker compose up -d` (`docker compose restart` does not read `.env` again). The log says `SECRET_KEY rotation detected`, and how many stored fields still need the old key. Two-factor sign-in and reminders work as before, with one exception: a two-factor secret still in the format of the earliest releases (the log counts them as `in the oldest format`) is refused until step 4. Only a database that has never started under v3.0.0 or later with the old key can hold one, or one whose earlier starts refused such a secret as copied; to avoid the gap, start this release once with the old key alone, then rotate.
4. **Re-encrypt:** `docker compose exec ovumcy /app/ovumcy reencrypt-fields`. It prints counts for each kind of field, and the id of an account whose oldest-format secret it converts or refuses as copied or moved, never a value. It changes nothing until a server of this release has started with the new key. You can stop it and run it again: it goes on where it was, and a run that was killed shows as `failed` in the operator journal. It exits with an error while a field is left that it could not move, and says how many. A field that neither key opens is left as it is; it was unreadable before the rotation too. The number the command gives as `left as they are` also counts values that a key does open but Ovumcy refuses, because they were copied or moved from another account or column. Another previous key does not help with those: the `field rebind` lines name the accounts of the copied and moved values, and [Upgrading from v2.5.x](#upgrading-from-v25x-field-encryption-is-rebound-on-start) says what to do with them.
5. **Remove the old key** when the command says that it is safe. First make sure that nothing else still runs with the old key as its `SECRET_KEY`: a second container, or a scheduled `ovumcy` command. What such a process saves later is sealed with the old key, and the command cannot foresee it; stop it and run step 4 again. Then delete `SECRET_KEY_PREVIOUS` (or the file and its setting) and run `docker compose up -d`. Every start warns while the old key is still set.

Keep a copy of the old key, away from the server, for as long as you keep backups made before step 4: a restored one needs it in `SECRET_KEY_PREVIOUS` again.

**After a leak of the key alone**, with nothing in the logs to suggest that it was used, do steps 2 to 5 at once. While the old key is accepted, someone who holds it and can write to the database can still plant a value that the server reads. Step 4 cannot tell such a value from a real one: it seals it under the new key, and it stays in use after the old key is gone. If someone may have written to the database, follow the next paragraph instead.

**When a copy of the database may have leaked too, or the key may have been used, do not set the old key.** Revoke every account's access first, then rotate: [Incident Response → Contain all](incident-response.md#contain-all). Whoever has both can read every two-factor secret and webhook address, and re-encrypting them would keep them in use. Rotate without `SECRET_KEY_PREVIOUS`: the old secrets stop working at once, and owners set up two-factor sign-in and reminders again as described under [What a rotation breaks](#what-a-rotation-breaks).

The old key is only read with. Nothing new is sealed under it, and it opens no cookie, session, reset link or calendar feed. The command also works without a rotation: it adds the key's name to fields written by an older release. Run it from the same release as the server: an older server cannot read what it writes, so the command stops when no server of its own release has started with this key. It cannot see a later downgrade that kept the key.

### What a rotation breaks

The first three points apply when the old key was **not** set in `SECRET_KEY_PREVIOUS`, or was removed too early. Setting it again, if you still have it, brings the fields back.

- Without the old key, a rotation leaves the `users.totp_secret` ciphertexts of TOTP-enabled accounts undecryptable. Sign-in refuses those accounts rather than send them to a 2FA challenge no code could pass: after the correct password (or a provider sign-in through a linked identity) it is refused with `two-factor unavailable` (`403` on the password route; the OIDC callback redirects to `/login` with that message) and issued no session. The owner's way back is `/forgot-password` with the password and the recovery code, which does not consult TOTP; the dead enrolment stays on the account, so they then turn 2FA off in Settings with their password and the new recovery code the reset showed them (no authenticator code can verify, and the code is spent), create another recovery code, and enrol again under the new secret if wanted; otherwise the next sign-in is refused again. Someone who has lost the recovery code or forgotten the password has no self-service path back and needs the operator to run `ovumcy reset-password --full <email>` (it clears the dead enrolment, the recovery code and the OIDC links, and sets the temporary password you type), which requires shell or container access — see [Running the operator CLI against the container](#running-the-operator-cli-against-the-container) — and, because a forced reset also revokes the account's calendar feed, a restore fence the command can confirm: through `docker compose exec` on the bundled stacks it already can, while a server that has never started with `CALENDAR_FEED_FENCE_PATH` configured has to be started once with it before the reset runs (see [Calendar Feed Restore Fence](#calendar-feed-restore-fence)).
- An **OIDC-only account** (signed up through the provider, never set a local password) with TOTP enrolled is locked out by such a rotation: the provider sign-in is refused (`two-factor unavailable`) and the callback lands back on `/login`, and with no local password there is no `/forgot-password` path either. There is no self-service path. Run `ovumcy reset-password --full <email>` (same shell access and restore-fence requirement as above): it clears the dead TOTP enrollment, the recovery code and the OIDC links, and sets the temporary password you type. Hand that to the owner; under `hybrid` they sign in with it, are made to change it, and then relink the provider from Settings. Under `OIDC_LOGIN_MODE=oidc_only` `/forgot-password` is closed, so every refused account needs the operator: `ovumcy reset-password --full <email>`, then `ovumcy link-oidc-identity` so the owner can sign in through the provider again.
- It also breaks the **other** field-encrypted column, `users.webhook_url`. The daily reminder pass fails safe rather than delivering to a garbage target: it skips that owner (logging only the owner id) and keeps going for everyone else. Nothing surfaces in the UI, so reminders simply stop for those accounts until each owner re-saves their endpoint in Settings. The pass's summary names them: `ovumcy notify --dry-run` lists the skipped owners as `owners whose data could not be read`, and with `--fail-on-delivery-error` it exits non-zero, so you can verify a rotation this way without sending anything.
- Every rotation **disarms armed calendar (`.ics`) feeds**, with or without the old key. The feed verifier is a keyed MAC derived from the application secret, and a MAC that no longer matches is refused outright — deliberately never re-checked against the row's older bcrypt hash. Subscribed calendar clients get `404` until each owner generates a fresh subscribe URL from Settings. Plan a rotation as a "re-issue the feed URLs" event. The first start under the new secret does not merely refuse those feeds, it **clears every armed feed row** (legacy pre-migration-032 rows included) and prints `SECRET_KEY rotation detected: N armed calendar feed(s) disarmed`, so switching back to the old secret later cannot make a leaked subscribe URL work again. The first start after upgrading to a release that carries the sentinel disarms those legacy rows outright rather than adopting them as its baseline — nothing in such a row records which secret minted it, so a rotation performed **in that same maintenance window** would otherwise go unnoticed. It prints `calendar-feed key epoch recorded for the first time: N legacy calendar feed(s) predating the keyed MAC disarmed`, and owners whose subscription dates back that far re-generate their URL once. A new installation has no such row and the line stays absent. One sharp edge remains: starting the app with a mistyped `SECRET_KEY` counts as a rotation and permanently disarms every armed feed, not only legacy ones; fixing the typo does not bring them back, and each owner re-generates the URL.
- See the *SECRET_KEY Usage Map* section in [SECURITY.md](../SECURITY.md) for the per-subsystem impact table these bullets summarize.
- **If the secret is lost entirely** (no backup, no way to recover the old value), this is worse than a planned rotation: there is no key to roll forward from, so every `users.totp_secret` ciphertext is permanently unrecoverable — not just temporarily undecryptable — because the encryption key is derived from `SECRET_KEY` via HKDF with no escrow copy stored anywhere. All existing sealed cookies and sessions invalidate the same as with a rotation. A 2FA-enabled account is refused at sign-in (`two-factor unavailable`), as after a rotation: it recovers on its own through `/forgot-password` with its password and recovery code, then turns 2FA off with the password and the newly issued recovery code, and enrols again; without the recovery code, or under `oidc_only`, it needs `ovumcy reset-password --full`. An account with `local_auth_enabled=false` (OIDC-only) and no TOTP keeps a self-service path: its `(issuer, subject)` link is stored in plaintext and the OIDC state cookies are minted under the *current* secret, so a fresh provider sign-in still works. An OIDC-only account **with** TOTP does not — it needs `ovumcy reset-password --full <email>`, as in the OIDC-only bullet above. The other accounts with no self-service path back in are the local-auth ones whose password is forgotten; each needs an operator to run `ovumcy reset-password <email>` to regain access (with `--full` if the account had two-factor sign-in, which is otherwise still refused) — under the same restore-fence requirement as in the rotation bullet above. Treat total secret loss as a data-loss event, not a rotation, in your incident runbook.

## Backup and Restore Contract

The supported self-hosted backup contract is intentionally narrow:

- Back up the SQLite data volume before every upgrade and before any manual recovery work.
- Treat every backup archive as sensitive health data.
- **A backup keeps what an erasure removes, until the backup itself is gone.** Clear-data, account deletion and the smaller deletes an owner makes erase the live database only; every copy taken before them still holds the erased records until it rotates out or is destroyed. Set a backup retention period you can state to the people whose data the instance holds, and destroy copies past it. What else an erasure does not reach — older SQLite files, snapshots, Postgres — is in [What an Erasure Does Not Reach](security/data-handling.md#what-an-erasure-does-not-reach).
- Keep `.env` and the application secret backup (`SECRET_KEY` value or the file behind `SECRET_KEY_FILE`) separate from the SQLite data archive.
- **Do not back up the `ovumcy_fence` volume, and never restore it alongside the database.** It is not data — losing it costs one round of re-generated calendar-feed subscribe URLs, one sign-in for every owner, re-entered webhook URLs and a new password from you for every owner who signs in with one (`ovumcy reset-password`) — and restoring it together with the database is the one action that defeats it. See [Calendar Feed Restore Fence](#calendar-feed-restore-fence).
- Expect existing auth-related cookies to become invalid if you restore data with a different application secret. With the [restore fence](#calendar-feed-restore-fence) mounted, a restore under the **same** secret also signs every owner out, clears every stored webhook endpoint, revokes every local password and recovery code, deletes every OIDC identity link and clears every TOTP enrollment on the next start (the startup line says `this database is not the one this instance last wrote` and counts each): a sign-out, password reset or webhook removal made after the backup point would otherwise be rolled back with the database. A restore leaves no self-service sign-in: every owner needs a new password from you (`ovumcy reset-password <email> --full`), and under `OIDC_LOGIN_MODE=oidc_only` also `ovumcy link-oidc-identity <email> --issuer <issuer> --subject <subject>`, with the pair taken from the identity provider (confirm the subject there; the backup's `oidc_identities` table is a hint only, because a link an intruder added would be re-created from it).
- The SQLite database runs in WAL mode, so the data volume can also hold `ovumcy.db-wal` and `ovumcy.db-shm` next to `ovumcy.db`. The whole-volume archive flow below captures all three together — necessary, but on a running instance not sufficient. `tar` reads the three files one after another, and a checkpoint landing between the read of `ovumcy.db` and the read of `ovumcy.db-wal` writes the WAL into the main database file *after* that file was read, then empties the WAL *before* it is read: the archive carries all three files and is still missing a commit that was in the database before the backup began. Stop the app before you archive the data volume, and run no mutating `ovumcy` command (`users create`, `users delete`, `reset-password`, `webhook set`, `users set-email`, `link-oidc-identity`) while you do. The same applies, for the same reason, if you copy individual files instead; stopping the app also checkpoints the WAL into the main database file. **Do not use a live snapshot, atomic or not.** An atomic snapshot avoids the checkpoint race, but a copy of the running instance can still bring back a credential that was being revoked when it was taken (see [Calendar Feed Restore Fence](#calendar-feed-restore-fence)); a copy you already hold from a running instance restores only through [Restoring a backup taken online](#restoring-a-backup-taken-online).

For the bundled local/private Postgres stack, use native PostgreSQL backup tooling instead of the SQLite archive workflow. Run it with the app stopped (`docker compose stop ovumcy` first, `docker compose start ovumcy` after) and no mutating operator command running: a dump of the running instance can bring back a credential that was being revoked when it was taken, and restores only through [Restoring a backup taken online](#restoring-a-backup-taken-online).

```bash
set -euo pipefail
umask 077   # every file this script writes is readable by you alone
mkdir -p backups && chmod 700 backups
DUMP_FILE="backups/ovumcy-postgres-$(date -u +%Y%m%dT%H%M%SZ).sql"

docker compose exec -T postgres sh -lc 'pg_dump -U "$POSTGRES_USER" "$POSTGRES_DB"' > "$DUMP_FILE.tmp"
grep -q '^COPY public\.' "$DUMP_FILE.tmp"
grep -q '^-- PostgreSQL database dump complete' "$DUMP_FILE.tmp"
mv "$DUMP_FILE.tmp" "$DUMP_FILE"
echo "$DUMP_FILE"
```

Run the backup and restore blocks in this section as scripts (`bash backup.sh`), not pasted into your login shell: under `set -e` the first failing command ends the shell it runs in. Every dump gets a name of its own, so a new one never replaces an older generation; it is written to `*.tmp` and renamed only once it holds table data and ends with `pg_dump`'s completion line, so a failed or cut-off run leaves no file under a backup's name.

Restore with the app stopped, the target database intentionally selected, and the existing schema dropped first. The block checks the dump you chose and takes a rollback dump of the current database, under its own name, before anything is dropped:

```bash
set -euo pipefail
umask 077
DUMP_FILE="backups/ovumcy-postgres-20260101T000000Z.sql"   # the generation to restore
ROLLBACK_FILE="backups/ovumcy-postgres-rollback-$(date -u +%Y%m%dT%H%M%SZ).sql"

grep -q '^COPY public\.' "$DUMP_FILE"
grep -q '^-- PostgreSQL database dump complete' "$DUMP_FILE"

docker compose exec -T postgres sh -lc 'pg_dump -U "$POSTGRES_USER" "$POSTGRES_DB"' > "$ROLLBACK_FILE.tmp"
grep -q '^-- PostgreSQL database dump complete' "$ROLLBACK_FILE.tmp"
mv "$ROLLBACK_FILE.tmp" "$ROLLBACK_FILE"

docker compose exec -T postgres sh -lc 'psql -v ON_ERROR_STOP=1 -U "$POSTGRES_USER" "$POSTGRES_DB" -c "DROP SCHEMA public CASCADE" -c "CREATE SCHEMA public"'

docker compose exec -T postgres sh -lc 'psql -v ON_ERROR_STOP=1 -U "$POSTGRES_USER" "$POSTGRES_DB"' < "$DUMP_FILE"
```

The `DROP SCHEMA` command destroys everything currently in that database; it runs only after the chosen dump passed both checks and the rollback dump was written. If the restore goes wrong, replay `$ROLLBACK_FILE` through the same two `psql` commands.

Both additions are load-bearing:

- **Dropping the schema** is the Postgres equivalent of `docker volume rm ovumcy_data` + `docker volume create` on the SQLite path, and for the same reason: the restore has to start from an empty target. A plain `pg_dump` writes `CREATE TABLE` followed by `COPY` and carries no `DROP` of its own, so against a database that still holds its schema every `CREATE TABLE` fails — and `COPY`, one all-or-nothing statement per table, only lands in a table that is still empty.
- **`-v ON_ERROR_STOP=1`** makes `psql` treat those failures as failures. Its default is to run past every error and exit `0` regardless, which is what lets a restore that moved none of the data report success.

Without both, the restore's outcome depends on the state of the target database, and the three cases are indistinguishable from outside — all of them exit `0` after printing roughly 40 `ERROR:  relation "…" already exists` lines to stderr:

| State of the target database | What the documented command actually did |
| --- | --- |
| Tables empty (fresh volume, rehearsal stack) | Restored every row — the case that makes the procedure look correct |
| Partial loss (some rows survived) | Restored **nothing**; the missing rows stayed missing |
| Data intact, or drifted since the backup | Restored **no row**, and rewound every **sequence** to the value it held in the backup — `setval` is the one statement in a plain dump that succeeds against a populated schema. The operator is looking at the wrong generation of data on a database whose next insert lands on an id that is already taken |

With the drop step and `ON_ERROR_STOP=1`, the same restore prints no `ERROR:` lines, exits `0`, and brings back every table, row and sequence the dump carried.

Two differences to the dump you took survive it, and neither of them is your data, so do not read either as a failed restore:

- `pg_dump` 17.6 and newer wrap every dump in a fresh random `\restrict …` / `\unrestrict …` pair, so no two dumps of the same database are ever byte-identical.
- Dropping and recreating `public` leaves a schema that `initdb` did not create, so every dump taken *after* a restore carries an `ALTER SCHEMA public OWNER` / `COMMENT ON SCHEMA public` / `REVOKE USAGE ON SCHEMA public` block that the dump taken before it did not.

Compare two dumps by their `COPY` blocks and their `setval` lines rather than with a byte-for-byte `diff`.

A clean exit now means the two commands ran, not that the data came back. The checks before the drop refuse an empty or cut-off file, not a dump of the wrong generation or of an already empty database: such a dump replays into a freshly dropped schema without a single error and exits `0` just the same, leaving the stack healthy and blank or holding the wrong data. Finish through [Post-Restore Verification](#post-restore-verification) — `/readyz` and a normal page load stay green on an empty database, so neither closes out a Postgres restore either.

Keep the SQL dump and `.env` / application-secret backup separate, just as you would for the SQLite baseline. The backup script writes the dump owner-only (`umask 077`, a `backups` directory of mode `700`); encrypt it before it leaves the host, as [Encrypting Backups](#encrypting-backups) shows.

The same rule applies to the public Postgres reverse-proxy stacks. Back up PostgreSQL with `pg_dump` or your platform-native Postgres snapshot tooling — with the app stopped, as above; do not try to apply the SQLite file-copy runbook to those stacks. The two restore requirements above — empty the target first, and run `psql` under `-v ON_ERROR_STOP=1` — are properties of `pg_dump` and `psql` rather than of the bundled stack, so they hold wherever you replay a plain dump.

Recommended baseline:

- Use the default Docker named volume when possible.
- Keep at least one recent rollback backup before replacing production data.
- Verify a restore by working through [Post-Restore Verification](#post-restore-verification), not by checking that the app is up. `/readyz` and a normal page load are worth running — a restore changes the storage layer, which is the half `/healthz` deliberately does not check — but they are steps 2-3 of that checklist, and every signal they cover stays green on an empty database. Reading data back is the step that decides whether to trust the restore.

Bind mounts are still valid, but they are an advanced operator path. For bind mounts, stop the app and back up the mounted directory with normal filesystem tools while preserving file contents and access permissions.

A bind-mounted directory must be writable by the container user: the image runs as `10001:10001` and never as root, so a directory the Docker daemon creates for you (owned by `root`) or one owned by your own login makes the app fail at boot with a permission error on the database path. Create it first and hand it over — for example `mkdir -p ./data && sudo chown -R 10001:10001 ./data` for a mount at `/app/data`, and the same for any bind-mounted fence directory (`/app/fence`). Named volumes are initialised from the image with that ownership, which is why they need no such step. The app creates the database files `0600` and tightens them to that on every start, but it never changes the mode of a directory it did not create: make a bind-mounted directory owner-only too — `sudo chmod 700 ./data` — so other users on the host cannot list it.

## Restoring a Backup Taken Online

Use this procedure for every copy of the database taken while the server ran — an archive or atomic snapshot of the live data volume, a `pg_dump` or platform snapshot of a running Postgres — whatever version it ran, and for every copy taken while `ovumcy users create`, `ovumcy users delete`, `ovumcy reset-password`, `ovumcy webhook set`, `ovumcy users set-email` or `ovumcy link-oidc-identity` ran. The fence marker inside such a copy can agree with the fence file while the revocation it was recorded for is missing ([Calendar Feed Restore Fence](#calendar-feed-restore-fence) says how), so agreement proves nothing about it. The procedure removes the file, so the next start reads a restore and revokes everything a backup could bring back.

One exception: a copy with no `calendar_feed_restore_fence` row in `app_state` (see *Checking a copy you already hold* below), such as one taken under a release older than v2.0.0. Do not remove the fence file for it: a file beside a database with no marker is already read as a restore, while no file and no marker together are read as a first start, which revokes nothing. If the instance has no fence file yet, run `ovumcy reset-password --id <id> --full` for every account before you reopen access.

1. Stop the app.
2. Restore the database the way your stack does: [Docker Named Volume Restore](#docker-named-volume-restore) up to, not including, its final `docker compose up -d`, or the Postgres commands above.
3. Before the next start, remove the fence file from the volume mounted at `/app/fence` — `ovumcy_fence` on the base compose file and on the `docker run` in the [README](../README.md); on the example stacks `docker volume ls` shows it with the compose project prefix, such as `postgres_ovumcy_fence`:

   ```bash
   docker run --rm -v ovumcy_fence:/fence alpine:3.24.1 rm -f /fence/calendar-feed.fence
   ```

4. Start the app and read the startup log. The fence finds no file beside a restored marker and treats the start as a restore: every armed calendar feed is disarmed, every owner is signed out, every stored webhook endpoint is cleared, every local password and recovery code is revoked, and every OIDC identity link and TOTP enrollment is removed, and the log line names each count. A start that logs no such line did not read a restore — check that step 3 ran against the volume the container actually mounts before anyone signs in.
5. Work through [Post-Restore Verification](#post-restore-verification). Every owner needs a password you set with `ovumcy reset-password <email> --full` (step 9 there), and under `OIDC_LOGIN_MODE=oidc_only` also `ovumcy link-oidc-identity`; a restore leaves no self-service sign-in. Under `oidc_only` the owner's first SSO sign-in after that lands on `/reset-password`, where they finish the forced password change. Owners then re-enroll TOTP from settings.

**Checking a copy you already hold.** The one check from outside compares the marker inside the copy with the live fence file, read with the app stopped, right before the restore. The marker is the `value` of the `app_state` row whose `key` is `calendar_feed_restore_fence` — `SELECT value FROM app_state WHERE key = 'calendar_feed_restore_fence';` with `sqlite3` against `ovumcy.db` in an extracted copy of the archive, or the `calendar_feed_restore_fence` line of the `COPY public.app_state` block in a plain dump. The file reads with `docker run --rm -v ovumcy_fence:/fence:ro alpine:3.24.1 cat /fence/calendar-feed.fence`. If the two differ, the restore is read as one on the next start without removing anything and revokes as in step 4. If they are equal, it is not, and the state from before a revocation can come back: follow the steps above. Equality in a copy taken online proves nothing about it.

## Docker Named Volume Backup

The base `docker-compose.yml` pins its volumes to the names `ovumcy_data` and `ovumcy_fence`, and the commands below use them. **The reverse-proxy example stacks do not pin a name**, so Docker prefixes each volume with the compose project name (by default the directory name: `caddy_ovumcy_data` and `caddy_ovumcy_fence` when the stack lives in a directory called `caddy`); the Postgres stacks keep the database in `postgres_data` and take the Postgres path above instead, with only the fence volume prefixed. Before you run any command below against another stack, find the real names with `docker volume ls`, and confirm which volumes the running container mounts with `docker inspect --format '{{json .Mounts}}' <container>` (the `Name` of the entry whose `Destination` is `/app/data`, and of the one at `/app/fence`). A command that names a volume the stack does not mount either stops at its own checks or acts on a volume the app never reads. Then replace every `ovumcy_data` and `ovumcy_fence` in the commands, here and in the restore procedures, with those names.

Stop the app first — `docker compose stop`, then `docker compose start` once the archive is written — and run no mutating operator command (`ovumcy users create`, `ovumcy users delete`, `ovumcy reset-password`, `ovumcy webhook set`, `ovumcy users set-email`, `ovumcy link-oidc-identity`) until it is. Archiving the live volume runs the checkpoint race described in [Backup and Restore Contract](#backup-and-restore-contract): the archive comes back carrying all three WAL-set files and missing a commit that was already in the database when it started, and nothing about the run reports a problem. An atomic snapshot of the live volume avoids that race, but nothing in the copy says whether an operator command was mid-write when it was taken, so an archive or snapshot of a running instance restores only through [Restoring a backup taken online](#restoring-a-backup-taken-online).

A portable manual backup flow is:

```bash
# Stop the app first: archiving the live volume can drop a commit that was
# already in the database, and the run reports nothing. The stop/start commands
# are in the paragraph above this block, under "Docker Named Volume Backup".
set -euo pipefail
umask 077
mkdir -p backups && chmod 700 backups
BACKUP_FILE="ovumcy-data-$(date -u +%Y%m%dT%H%M%SZ).tgz"

docker run --rm \
  -e BACKUP_FILE="$BACKUP_FILE" \
  -e OWNER="$(id -u):$(id -g)" \
  -v ovumcy_data:/source:ro \
  -v "$PWD/backups:/backup" \
  alpine:3.24.1 \
  sh -euc 'umask 077 && cd /source
    tar czf "/backup/$BACKUP_FILE.tmp" .
    tar tzf "/backup/$BACKUP_FILE.tmp" > /tmp/list
    grep -q "ovumcy\.db$" /tmp/list
    chown "$OWNER" "/backup/$BACKUP_FILE.tmp"
    mv "/backup/$BACKUP_FILE.tmp" "/backup/$BACKUP_FILE"'
echo "backups/$BACKUP_FILE"
```

Run it as a script (`bash backup.sh`), not pasted into your login shell: under `set -e` the first failing command ends the shell it runs in. Every archive gets a name of its own, so a new one — the rollback backup a restore takes included — never replaces an older generation. It is written to `*.tmp` and renamed only once it lists cleanly and contains `ovumcy.db`, so a failed run leaves no file under a backup's name.

This archive contains sensitive user data. Store it like a secret, not like an ordinary log file. The script writes it owner-only (`umask 077`, a `backups` directory of mode `700`) and hands it to the user who ran it, so other users on the host cannot read it; [Encrypting Backups](#encrypting-backups) covers every copy that leaves the host.

## Docker Named Volume Restore

Use this restore flow only when you have already stopped the app and confirmed which backup archive should replace the current data. The block names the base compose file's volume, `ovumcy_data`; on a stack whose volumes carry the project prefix, substitute the real name that [Docker Named Volume Backup](#docker-named-volume-backup) shows how to find, in every command of the block (the `docker volume rm` and `docker volume create` included, which would otherwise act on a different volume than the one the app mounts). Run it as a script, like the backup. It checks the chosen archive and writes a rollback archive of the current volume, under its own name, before the volume is removed:

```bash
set -euo pipefail
umask 077
BACKUP_FILE="ovumcy-data-20260101T000000Z.tgz"   # the generation to restore
ROLLBACK_FILE="ovumcy-data-rollback-$(date -u +%Y%m%dT%H%M%SZ).tgz"

docker run --rm \
  -e BACKUP_FILE="$BACKUP_FILE" \
  -v "$PWD/backups:/backup:ro" \
  alpine:3.24.1 \
  sh -euc 'tar tzf "/backup/$BACKUP_FILE" > /tmp/list
    grep -q "ovumcy\.db$" /tmp/list'

docker compose down

docker run --rm \
  -e ROLLBACK_FILE="$ROLLBACK_FILE" \
  -e OWNER="$(id -u):$(id -g)" \
  -v ovumcy_data:/source:ro \
  -v "$PWD/backups:/backup" \
  alpine:3.24.1 \
  sh -euc 'umask 077 && cd /source
    tar czf "/backup/$ROLLBACK_FILE.tmp" .
    tar tzf "/backup/$ROLLBACK_FILE.tmp" > /dev/null
    chown "$OWNER" "/backup/$ROLLBACK_FILE.tmp"
    mv "/backup/$ROLLBACK_FILE.tmp" "/backup/$ROLLBACK_FILE"'

docker volume rm ovumcy_data
docker volume create ovumcy_data

docker run --rm \
  -e BACKUP_FILE="$BACKUP_FILE" \
  -v ovumcy_data:/target \
  -v "$PWD/backups:/backup:ro" \
  alpine:3.24.1 \
  sh -c 'cd /target && tar xzf "/backup/$BACKUP_FILE"'

docker compose up -d
```

The shipped `docker-compose.yml` hard-codes `container_name: ovumcy` and the volume names `ovumcy_data` and `ovumcy_fence`. A restore into a second (scratch) compose project on the same host would therefore reuse the live stack's container and volumes, and the volume removal above would delete the live data. For a scratch restore, give the project its own names with an override file. Then run every command above against the scratch project: each `docker compose` call takes `-p ovumcy-scratch -f docker-compose.yml -f docker-compose.scratch.yml`, and each `ovumcy_data` becomes `ovumcy_scratch_data`. A bare `docker compose down` in the same directory stops the live stack.

```yaml
# docker-compose.scratch.yml
services:
  ovumcy:
    container_name: ovumcy-scratch
volumes:
  ovumcy_data:
    name: ovumcy_scratch_data
  ovumcy_fence:
    name: ovumcy_scratch_fence
```

The scratch stack also needs its own host port. The compose file publishes `${PORT}`, so prefix the scratch `up` with a free one, for example `PORT=8081 docker compose -p ovumcy-scratch -f docker-compose.yml -f docker-compose.scratch.yml up -d`. A variable set in the shell takes precedence over the value in `.env`.

The rollback archive the block writes is the way back if the restore goes wrong: restore `$ROLLBACK_FILE` with the same block.
When you restore into a manually recreated named volume, Docker Compose may print a warning that the volume was not created by Compose. In this workflow that warning is expected and does not by itself mean the restore failed.
After startup, verify the restored app using the health check appropriate for your deployment mode, then work through [Post-Restore Verification](#post-restore-verification) below. The health check tells you the app is up; it cannot tell you the data came back.

## Encrypting Backups

A dump or archive is a plaintext copy of every health record in the instance. The recipes above write it readable by you alone, which protects it from other users of the same host and nothing more. Encrypt every copy before it leaves the host: an off-site disk, a NAS share, a cloud bucket, a sync folder.

[age](https://age-encryption.org) is a small tool that does this with one key pair. Create the pair once, on a machine you trust, and keep the identity file (the private half) away from the backups, the server and its `.env`; anyone who holds both can read every backup:

```sh
(umask 077 && age-keygen -o ovumcy-backup-identity.txt)   # prints the public key: age1...
```

On the server, encrypt each new backup to the public key and remove the plaintext once the encrypted copy exists. The recipes hand every archive and dump to the user who ran them, so no `sudo` is needed:

```sh
set -euo pipefail
umask 077
RECIPIENT="age1..."                                   # the public key printed above
FILE="backups/ovumcy-data-20260101T000000Z.tgz"       # or a backups/ovumcy-postgres-*.sql dump
age -r "$RECIPIENT" -o "$FILE.age" "$FILE"
rm "$FILE"
```

The server needs only the public key, so a compromised server cannot read the backups it already wrote. To restore, decrypt the chosen generation back to the name the restore script expects, then run that script unchanged:

```sh
set -euo pipefail
umask 077
age -d -i ovumcy-backup-identity.txt -o backups/ovumcy-data-20260101T000000Z.tgz backups/ovumcy-data-20260101T000000Z.tgz.age
```

Delete the decrypted copy once [Post-Restore Verification](#post-restore-verification) is done. `gpg --encrypt` to a public key works the same way if you already use it.

## Post-Restore Verification

Steps 1-3 below check that the app is **up**. Steps 4 and 5 are the ones that check your **data came back** — step 4 that there is data at all, step 5 that it is the data from the backup — and between them they catch the two failures this procedure would otherwise hide.

The first is an archive that missed the database: it restores into an instance that boots cleanly, reports healthy, answers `/readyz` with `200`, and renders a perfectly ordinary login page. The usual way to end up with one is a per-file copy of `ovumcy.db` taken while the app was running — on an instance that has not yet checkpointed, nearly the whole database still lives in `ovumcy.db-wal` and the main file is close to empty.

The second is a restore that never ran. It has no empty-looking symptom at all: the instance is healthy and fully populated, because nothing was replaced. This is the Postgres shape — a `psql` restore into a database that still holds its schema can leave every row exactly as it was and still exit `0` (see [Backup and Restore Contract](#backup-and-restore-contract)) — and step 4 passes on it, because the records it asks about are indeed there. Do not stop at step 3, and do not stop at step 4.

After restore:

1. Confirm the container becomes healthy.
2. Confirm `/healthz` **and** `/readyz` respond successfully using the health check appropriate for your deployment mode.
3. Open the main UI once and verify the app renders normally.
4. Set a new password for an account you can test with — `ovumcy reset-password <email>` if the restore revoked local passwords (step 9) — then sign in and confirm the records are there: open the calendar on a month you know had entries before the backup, or download `Settings → Export` and compare it against an export taken before the restore. Do this even when the app looks perfectly healthy — every signal above stays green on an empty database.
5. Confirm the records are the ones **from the backup**, not the ones that were already in place. Before starting the restore, name a signal that is known to differ between the current database and the backup — the entry count for a month you edited since the dump was taken, a specific entry that exists in only one of the two — and check that signal afterwards. Phrase it so it can fail: "the calendar still shows entries" passes on a restore that did nothing, while "July shows 12 entries, not the 3 it showed an hour ago" does not. If you cannot name a differing signal, take a `Settings → Export` immediately before the restore and diff it against one taken after; an export that comes back unchanged after restoring a different generation of data is the failure, not a reassurance.
6. If you restored with a different `SECRET_KEY`, expect existing auth sessions and sealed cookies to be invalid and require a fresh sign-in. Read that expectation carefully against step 4, because the two failures look similar for one screen and mean opposite things: a changed key does not touch passwords (password hashes do not depend on `SECRET_KEY`) — 2FA is the part that breaks unless the backup's key is set in `SECRET_KEY_PREVIOUS`, and the recovery path for it is in [Secret Handling and Rotation](#secret-handling-and-rotation). A sign-in with the password you just set in step 4 that is rejected as *wrong credentials* is not a key symptom at all, and neither is `reset-password` reporting that it found no such account; both mean the account is not in the restored database, which is step 4 failing.
7. When the startup log reports a restore, expect every armed calendar feed to be gone, and tell the owners on this instance to re-generate theirs from `Settings → Calendar feed`. If the feed was on only because the server used it before the upgrade, that start also turns it off and says so in the log: set `CALENDAR_FEED_ENABLED=true` first. A restore returns the feed columns to their state at backup time, so a subscription an owner revoked or rotated *after* that backup was taken would otherwise come back live at its old URL; the [restore fence](#calendar-feed-restore-fence) disarms all of them on the boot that follows instead, before the instance accepts a request. Read the startup log to confirm it did: a line naming the disarmed count is the fence working. A line saying the fence is *unavailable* means it disarmed for a different reason — it has nowhere to keep its marker — and that it will keep disarming on every start until you mount one. The start reads a restore when the marker inside the restored database differs from the fence file: any backup taken with the server stopped and older than the last change the fence records (a calendar-feed change, a sign-out, a password or other credential change, a webhook change), and every copy taken online once you follow [Restoring a backup taken online](#restoring-a-backup-taken-online), which removes the file for that reason. When the two agree, the start is an ordinary restart and disarms nothing: no change the fence records happened after the backup, so there is nothing to roll back — the case the paragraph after that procedure's steps describes. The one case the fence cannot see is a revocation made after a downgrade to a release older than v2.0.0 ([steps](upgrade-history.md#downgrading-past-a-migration-older-than-053)). Only the account itself can arm a feed again: every account is the sole owner of its own data, so there is no operator surface that regenerates another owner's subscription. Detail: [docs/gdpr.md → Backup Restore and the Calendar Feed](gdpr.md#backup-restore-and-the-calendar-feed).
8. If the backup you restored predates a `clear-data` or account deletion, that erasure did not happen in the restored database — the records it was meant to remove are back, exactly as calendar-feed columns are. `clear-data` and account deletion have no server-side memory of having run once outside the rows they touched, so nothing in the restored data flags that an owner asked to erase it. Check the operator's own request log or ticket history for any clear-data/delete-account request timestamped after the backup, and re-apply it manually if one exists. Detail: [docs/gdpr.md → Backup Restore and Erasure](gdpr.md#backup-restore-and-erasure).
9. When the startup log reports a restore, expect every local password to be revoked, and set a new one for each owner: `ovumcy reset-password <email> --full`, through [`docker compose exec`](#running-the-operator-cli-against-the-container) on the running stack. The owner then signs in with it and is made to choose their own. A restore brings back the password hash each account had at backup time, which may be the compromised one an operator reset replaced after it; nothing in the restored rows says which accounts that applies to, so the boot that reads the restore revokes all of them. The same boot deletes every OIDC identity link and clears every TOTP enrollment, for the same reason (a link or authenticator an operator removed after the backup point would come back), so a restore leaves no self-service sign-in and an OIDC-only owner has no way in until `--full` resets the account. Under `OIDC_LOGIN_MODE=oidc_only` the owner cannot sign in with the new password, so run `ovumcy link-oidc-identity <email> --issuer <issuer> --subject <subject>` too; confirm the subject with the identity provider, because the backup's `oidc_identities` table is a hint only (a link an intruder added would be re-created from it). The owner's first SSO sign-in after that lands on `/reset-password`, where they finish the forced password change the reset set. Both commands take the account as `<email>` or as `--id <id>`. Afterwards the owner re-enrolls TOTP from settings (and, under `hybrid`, re-links SSO from settings; under `oidc_only` there is no settings page without a sign-in, so the operator's `link-oidc-identity` above is the only way back). The startup line names how many passwords, links and enrollments were removed. Until the server has started once over the restored database, `ovumcy notify` refuses to run, so a cron or sidecar pass cannot deliver to a webhook endpoint the restore brought back.

## Calendar Feed Restore Fence

An owner who revokes their `.ics` calendar feed expects the old subscribe URL to be dead for good. A database restore would undo that on its own: the feed columns come back exactly as the backup holds them, and nothing in the restored rows records that a revocation ever happened.

Ovumcy closes that itself. It keeps a marker in two places — one inside the database, one in a file at `CALENDAR_FEED_FENCE_PATH` — and advances both together on every change to the set of armed feeds. A restore rolls back only the copy inside the database, so the two disagree, and the instance answers that on its next boot by disarming every armed calendar feed before the listener starts. Owners re-generate their subscribe URLs, and a revocation made since the backup does not come back. The one exception is a revocation made after a downgrade to a release older than v2.0.0, which has no fence and leaves no trace in the file: delete the fence volume before upgrading again ([steps](upgrade-history.md#downgrading-past-a-migration-older-than-053)).

The whole mechanism rests on where that file lives:

- **It must be outside whatever your database backups capture.** The bundled compose stacks mount a separate `ovumcy_fence` volume for it, which the documented backup and restore commands never touch. A fence kept inside the data volume comes back with the database, agrees with it, and detects nothing.
- **Never back it up, and never restore it.** It carries no health data and no secrets — it is an opaque marker — but losing it reads as a restore, with every consequence listed below. Restoring it beside the database is the one action that defeats the fence.
- **It guards sessions, passwords and webhooks too.** A boot that reads a restore also bumps every account's session version, clears every stored webhook endpoint, revokes every local password and deletes every OIDC identity link, TOTP enrollment and stored provider sign-out record (WEB-399, WEB-408): a sign-out, password change, operator reset, account deletion or webhook removal made after the backup point lives in columns the restore rolls back. Owners re-enter a webhook URL; the per-kind webhook choices and lead time stay. An owner signs in again with the password you set by `ovumcy reset-password <email> --full`, then re-enrolls TOTP and, under `hybrid`, re-links SSO from settings; under `OIDC_LOGIN_MODE=oidc_only` the operator links the identity with `ovumcy link-oidc-identity <email> --issuer <issuer> --subject <subject>` ([Post-Restore Verification](#post-restore-verification), step 9). Webhook removals and webhook settings saves advance the fence like feed changes do, and so does every sign-out, password change, TOTP toggle, OIDC link or unlink and `ovumcy users set-email`, so a restore across nothing but one of those is still seen. Signing in again in a browser that was still signed in is the exception: it ends that browser's earlier session but does not advance the fence, so a restore across nothing but that brings the earlier session back until it expires. The owner can end it under `Settings → Account → Signed-in devices`. `ovumcy users create`, `users set-email`, `webhook set` and `link-oidc-identity` therefore need the fence path, like `users delete` and `reset-password`.
- **`ovumcy notify` waits for the server.** Before it reads a single endpoint it checks, without writing, that the two markers agree, and refuses with "Nothing was sent" when they do not — a restored database the server has not booted over yet — or when it cannot see the fence. Run it where the server's fence file is visible, as for the commands below. `CALENDAR_FEED_FENCE_OPTOUT=true` lets it run without a fence, never over markers that disagree.
- **The fence is required.** A start with no usable fence — `CALENDAR_FEED_FENCE_PATH` unset, no volume behind it, or a path that cannot be read — is refused with an error naming the variable and this section, and writes nothing. In the container image a fence directory that is **not a mounted volume** counts as no usable fence too: the image sets `CALENDAR_FEED_FENCE_REQUIRE_MOUNT=true`, so a `docker run` with a data volume and nothing mounted at `/app/fence` — where the directory sits on the container's writable layer and is lost on every recreation, which the next start would read as a restore — is refused the same way, before anything is written. The check reads the directory's device number and `/proc/self/mountinfo` once at startup; any named volume, bind mount (Docker Desktop's included), Kubernetes volume, or volume mounted at an ancestor such as `/app` passes, and a host where it can read neither is refused rather than trusted. It cannot tell a volume that dies with the container (an anonymous volume, a Kubernetes `emptyDir`) from a persistent one: use a named volume, a bind mount or a persistent volume claim. A `tmpfs` or `ramfs` at `/app/fence` or `/app` (for example `--tmpfs /app/fence` on a read-only root filesystem) is refused too, naming the type: it lives in memory, so every restart of the container would lose the fence and the next start would revoke every owner's password as after a restore — use a named volume or a bind mount from disk. Mount a volume at `/app/fence` (`-v ovumcy_fence:/app/fence`; the README shows the full `docker run` form) and never recreate the container without it. The check runs on Linux only, and a bare binary leaves the variable unset and is unchanged; the operator CLI does not run it, since every command of it that revokes first needs two fence markers that agree, which a refused start never wrote. A fence that reads but cannot be written is refused too, before anything is written. **Declared residual:** setting `CALENDAR_FEED_FENCE_OPTOUT=true` starts the instance anyway; it disarms feeds on every start and warns in the startup log, but cannot see a restore, so a restored backup brings back sessions, replaced passwords, removed authenticators, unlinked SSO identities and webhook endpoints from the backup point. The calendar feed stays off on such a start unless `CALENDAR_FEED_ENABLED=true`. A restore made after the fence is back can bring back calendar feeds: a feed revoked or re-issued while the instance ran without a usable fence leaves no record outside the database, so when the old fence volume is mounted again beside a backup taken before the opt-out period, the two halves agree and the backed-up subscribe URL works again. The operator steps that close it are mounting the fence, removing the opt-out, and — after restoring such a backup — removing the fence file before the next start (the [restore procedure](#restoring-a-backup-taken-online)), then having each owner revoke and re-generate the feed from Settings.
- **Losing it reads as a restore.** A missing or recreated fence volume cannot be told from a restored database, so the next start disarms every feed, signs every owner out, clears every webhook endpoint, revokes every local password and deletes every OIDC link and TOTP enrollment, once — set new passwords with `ovumcy reset-password <email> --full`. Nothing else depends on it. A fence that reads but cannot be written is refused at startup and writes nothing; only under the opt-out does that start go ahead, and then it disarms the feeds. While the server runs, a fence file that fails to write for a moment (a full disk, an I/O error) fails an owner's feed or webhook change, which succeeds on retry once the file writes, rather than recording it in the database alone. A sign-out, password change, recovery-code rotation, second-factor change or sign-in-method link meeting the same failure is refused the same way, with nothing changed and the request answered as an ordinary retryable failure; a fence volume that reads as absent (unmounted) is refused too. Only clear-data and account deletion go ahead, because refusing them would keep health data the owner asked to have gone: the database half moves alone, and the next start treats it as a restore, with every consequence above, for as long as the file stays unwritable.
- **Run the operator CLI where the fence is visible.** `ovumcy reset-password` and `ovumcy users delete` both revoke calendar-feed access, `ovumcy webhook set` can withdraw a webhook endpoint, `ovumcy users set-email` and `ovumcy link-oidc-identity` revoke every session of the account, and `ovumcy users create` records the new account so that a restore across it is noticed, so before writing anything they confirm that the two markers agree and advance both — the same two halves the server's own writes advance — and refuse when they cannot be confirmed; never merely warn. They can do that wherever `CALENDAR_FEED_FENCE_PATH` names the server's own fence file: through [`docker compose exec`](#running-the-operator-cli-against-the-container) on the bundled stacks it already does, and a binary run outside compose is pointed at the same path the server runs with. It has to be the server's file itself. A copy of it is not the fence: the command would confirm and advance the copy, the server's own file would never move, and a later restore would agree with that untouched file — reviving exactly what the command removed. Wherever the command cannot confirm the fence — the variable unset, a relative path, no volume behind it, markers that disagree, or a server that has never started with the fence configured — it refuses, names the variable and the remedy, and changes nothing. That last case changes an old habit: on a server that has never run with `CALENDAR_FEED_FENCE_PATH`, a forced `reset-password` is refused too, so configure the fence for the server and start it once before recovering an account through the CLI.
- **The CLI and a running server share no lock, deliberately.** Each process writes the new token to the fence file first and then commits the database marker together with its own account write, in one transaction; serializing every operator command against the running server would cost more than the cases below. Without a backup in play the worst outcome is fail-closed: an operator command whose advance interleaves with the server's own — an owner revoking a feed or removing a webhook at the same moment — can leave the file holding one process's token and the database the other's, and the next start reads that as a restore, once, with the same disarm, sign-out and revocation as losing the fence. A backup taken during such an interleaving can fail the other way. The server's later advance can bring the file back into agreement with a database marker while the operator command's account write is still uncommitted, and a copy taken at that moment restores without being recognised and brings back the credential the command was revoking. Nothing inside such a copy tells it apart from a good one. So take backups only with the server stopped and no `ovumcy users create`, `ovumcy users delete`, `ovumcy reset-password`, `ovumcy webhook set`, `ovumcy users set-email` or `ovumcy link-oidc-identity` running, and restore any copy taken while the server ran through [Restoring a backup taken online](#restoring-a-backup-taken-online).
- **One server process per fence.** Running two or more server replicas against one database is unsupported: the lock that keeps one advance of the fence from interleaving with another lives inside a single process, so replicas sharing one fence file can leave its two halves holding different tokens, and replicas with a fence each disagree with the database half from the first write. Either way a later start reads a restore that never happened and revokes every feed, session, webhook endpoint and local password. Run one `ovumcy` server per database.

What happens when:

| Situation | What the instance does |
| --- | --- |
| Ordinary restart | Both markers agree. Nothing is disarmed, nothing is logged. |
| First start of a new installation, or the first start after upgrading to the release that added the fence | The marker is written to both places. The fence disarms nothing — an upgrade is not a restore. An upgrade from v1.9.2 or earlier still loses every armed feed on that start, to the key-epoch check instead ([details](upgrade-history.md#upgrading-from-v19x-to-200)). |
| A database restore, or a fence volume that was recreated | Every armed calendar feed is disarmed, every owner is signed out, every stored webhook endpoint is cleared, every local password is revoked, and every OIDC identity link and TOTP enrollment is removed; the startup log names each count. Set new passwords with `ovumcy reset-password <email> --full`; under `OIDC_LOGIN_MODE=oidc_only` also run `ovumcy link-oidc-identity <email> --issuer <issuer> --subject <subject>` (owners cannot re-link from settings there), and elsewhere owners re-link SSO from settings. Until this start, `ovumcy notify` refuses to run. |
| No fence available at all (no mount, `CALENDAR_FEED_FENCE_PATH` unset, or the path not writable; in the container image, also a fence directory on the container's writable layer) | **Without `CALENDAR_FEED_FENCE_OPTOUT=true` the start is refused**, naming the variable; an unreadable fence, and in the image a fence directory that is not a mounted volume, is refused before anything is written. With the opt-out: every armed calendar feed is disarmed **on every start**, and the startup log says so, names the variable and warns that a restore can revive sessions, replaced passwords, removed authenticators, unlinked SSO identities and webhook endpoints. A feed that was on only because the server used it before the upgrade goes off, until you set `CALENDAR_FEED_ENABLED=true`. Where the fence file only refuses writes while both markers agree, that is all that happens: the markers stay as they are, and the next start that can write the file signs nobody out. A restore can also revive a calendar feed's links: if the old fence volume is mounted again beside a backup taken before the opt-out period, the halves agree and the backed-up subscribe URL works again, so after restoring such a backup remove the fence file before the next start and have owners re-generate their feeds. The instance boots and everything else works; a database failure during the pass — the disarm, the marker drop, or the stamp — fails the start, as any database failure does. The calendar feed is effectively unavailable until you mount a fence. Unless the file only refused writes, the database also records that this instance started without a fence, which is what the row below reads, and the start **drops the database half of the marker**, so the first start that has the fence back reads the file against a database half it no longer matches and disarms once more before re-arming — the "database restore, or a fence volume that was recreated" row above — even when nothing was restored. A fence that fails only for a moment pays this too: a container that starts before its fence volume has mounted disarms every armed feed at that start and once more at the next healthy one, where before it would have found both halves agreeing. Start the volume first, or expect two rounds of subscribe URLs from one flaky mount. |
| First start **with** a fence whose **file is empty too** (an instance that had only ever started without one, or a brand-new fence volume) over a database stamped as having run unfenced | Every armed calendar feed is disarmed once, every owner is signed out, every stored webhook endpoint is cleared, every local password is revoked, **every OIDC identity link is deleted and every TOTP enrollment is cleared**, and the startup log says the fence was armed for the first time on a database that had run without it. Expected, not a fault — see the paragraph after this table — and the starts after it disarm nothing. Record each account's `(issuer, subject)` pair from your identity provider **before** this first fenced start, because no restore is involved and no earlier copy of `oidc_identities` is guaranteed to exist; afterwards set passwords with `ovumcy reset-password <email> --full` and, under `OIDC_LOGIN_MODE=oidc_only`, link each identity with `ovumcy link-oidc-identity`. |
| `CALENDAR_FEED_FENCE_PATH` set to a relative path | Refused at startup; the server does not boot. See the paragraph after this table. |
| `ovumcy reset-password`, `users create`, `users delete`, `users set-email`, `webhook set` or `link-oidc-identity` is run | Before writing anything, the command confirms the two markers agree and advances both, then reports where it advanced them. Wherever it cannot confirm that, it refuses and changes neither the fence nor the account. |

**Adding the fence to an instance that has been running without one costs one round of subscribe URLs, on purpose.** While no fence was available, nothing outside the database recorded that an owner revoked or rotated a feed — so a backup taken in that period is indistinguishable from the database it would replace, and restoring it puts every feed back at the URL it had. The instance stamps its database on each such start, and the first start that finally has a working fence reads that stamp, disarms every armed feed once, and then behaves normally. Expect it, tell your owners to re-generate their subscribe URLs from `Settings → Calendar feed`, and read the startup line to confirm it is that case and not a restore. The same start also does what a restore boot does to sign-in: it signs every owner out, revokes every local password and recovery code, **deletes every OIDC identity link and clears every TOTP enrollment**, so no account keeps a way in until you run `ovumcy reset-password <email> --full` for it. Before the first fenced start, record each account's `(issuer, subject)` pair from your identity provider (under `OIDC_LOGIN_MODE=oidc_only` you need it for `ovumcy link-oidc-identity <email> --issuer <issuer> --subject <subject>`; the table is deleted at that start and no restore supplies a copy), and plan for owners to re-enroll TOTP from settings. Any backup taken while the instance ran without a fence — one that never had one, or one that had a fence and then went without it for a while — disarms everything on the next fenced start, because such a start drops the database half of the marker as well as stamping the database. The price is one extra round: an instance that starts once with no fence configured pays one disarm at its next fenced start, covering any feed armed in between. A fence that was configured but could not be used — a mount that failed and later recovered — is contained by the other half of the same rule: a start without a usable fence drops the database half and nothing records it again until a fenced start, so no backup from that period can agree with the file. That is containment, not data loss — a calendar feed is regenerated in one click by its owner, and nothing else in the backup is affected.

If you run the binary outside compose, point `CALENDAR_FEED_FENCE_PATH` at a file in a directory your database backups skip, and use an absolute path: the server and the operator CLI each resolve a relative one against their own working directory, which are not guaranteed to be the same. Both refuse a relative path rather than resolve it — the server stops at startup with an error naming the variable and the value it was given, the same value the CLI already refuses. Leaving it unset is not an option even if nobody uses the calendar feed: the fence also guards sessions, passwords and webhooks, and the server refuses to start without it unless `CALENDAR_FEED_FENCE_OPTOUT=true`. The operator commands that need the fence (`users create`, `users delete`, `users set-email`, `reset-password`, `webhook set`, `link-oidc-identity`) refuse until a server has started at least once with a writable fence configured, and again after any start without one, because there is nothing yet for them to confirm.

## Safe Upgrade Procedure

Use this sequence for routine upgrades:

1. Confirm you know where the persistent volume or bind mount is stored.
2. Take a backup of the database before changing the image version.
3. Replace your compose file with the new release's and re-apply your own edits. An older copy silently ignores every `.env` setting it does not list, and lacks any volume or secret the new image expects. **A value `.env` already holds for a setting the old file did not forward takes effect at the first start of the new file**, so read `.env` before that start: an unreadable security toggle or a refused combination stops the app with an error naming the key, and an invalid rate limit or scheduler value is logged and replaced by the default. The compose files expect two things beside the image:
   - the `ovumcy_fence` volume at `/app/fence`. Without it the start is refused, naming `CALENDAR_FEED_FENCE_PATH` ([Calendar Feed Restore Fence](#calendar-feed-restore-fence));
   - the secret file `./secrets/ovumcy_secret_key`. `docker compose up` refuses to start until it exists. Put your **current** key into it, readable by uid `10001` ([Reverse Proxy Examples](#reverse-proxy-examples) has the commands), or delete both `secrets:` blocks and keep `SECRET_KEY` in `.env`. Never generate a new key for an existing instance: that is a key rotation.
4. Pull the new image and restart the service.
5. Wait for the container healthcheck to report healthy.
6. Confirm `/healthz` through the correct deployment-mode health check and open the main UI once to confirm the app is responding.
7. If the new version fails to start cleanly, roll back to the previous image tag and restore from backup if needed. **First read the upgrade notes of the new version below:** some symptoms need a setting, not a rollback. After an upgrade to 3.1.0, for example, a server opened over `http://` where nobody can sign in needs `COOKIE_SECURE=false`. **A rollback can lock every owner out** until you set each of them a new password; read [What a rollback does to sign-ins](#what-a-rollback-does-to-sign-ins) before you start. Going back from v3.0.0 has extra mandatory steps: [Downgrading from v3.0.0 to v2.5.0](#downgrading-from-v300-to-v250). Confirm such a restore through [Post-Restore Verification](#post-restore-verification) rather than by repeating steps 5-6: the container healthcheck and the main UI stay green on an empty database, so they say the rollback booted, not that the data is back.

Migrations apply automatically on every boot: there is no `-migrate` flag or manual step to run (unlike tools such as Miniflux). Starting the new binary or image runs any pending embedded migrations against the database before the server accepts traffic, in order, forward-only, with no down-migration path — this is why step 2 (backup before restart) is mandatory rather than optional.

Practical Docker flow for the local/private base compose path:

```bash
docker compose pull
docker compose up -d
docker compose ps
curl -fsS http://127.0.0.1:8080/healthz
```

If you changed `HOST_BIND_ADDRESS` or `PORT`, adjust the host-side health-check URL accordingly.

For the public reverse-proxy example stacks, run the same `docker compose pull`, `docker compose up -d`, and `docker compose ps` sequence inside the example directory, then verify `https://your-domain.example/healthz` through the proxy instead of expecting a host-level `127.0.0.1:8080` listener.

Keep `OVUMCY_IMAGE` on a concrete release tag and update it intentionally during upgrades instead of relying on a floating `latest`.

### Upgrading to 3.1.0

Read this before the first start of v3.1.0. From a release older than v3.0.0, read [Upgrading to 3.0.0](#upgrading-to-300) as well.

Leave `SECRET_KEY` as it is for the upgrade. If you want a new key, rotate it afterwards, as a step of its own ([steps](#rotating-the-key-without-losing-stored-fields)).

- **`COOKIE_SECURE` is on when it is unset.** Up to v3.0.1 it was off. Nothing changes if your `.env` or compose file sets it to `true` or `false`; the example proxy stacks set `true`, and the root `.env.example` sets `false`. If it is unset or empty:
  - **Opened over plain `http://`** (a home server on a LAN address): the login page opens, but signing in brings you back to it or answers `Forbidden`, because the browser drops the cookies. Set `COOKIE_SECURE=false` and restart to keep the old behaviour. The data is not affected.
  - **`PUBLIC_BASE_URL` starts with `http://`**: the server refuses to start and names both settings. Set `COOKIE_SECURE=false`, or change the address to `https://`.
  - **Opened over `https://`**: every browser is signed out once, because the cookies get new names. Set `COOKIE_SECURE=true`, which also turns on `Strict-Transport-Security`; the unset default leaves that header off. The earlier sessions are not revoked, only their cookies are no longer read under the old name: if the app was ever opened over `http://`, change the password, which ends them.

  While the variable is unset, every start logs a `NOTE: COOKIE_SECURE is unset` line.
- **Reminder webhooks go only to `https` on port 443 or 8443.** Up to v3.0.1 `http` and every port were accepted. After the upgrade a stored address outside that rule gets no reminders. Nothing stored is changed or deleted: the owner sees the reason on the settings page, and every start logs how many stored and enabled addresses are refused. This affects a typical LAN ntfy or Gotify address such as `http://192.168.1.20:8080/topic`. To keep the old behaviour:
  - For that address, set `WEBHOOK_ALLOW_HTTP=true` and `WEBHOOK_ALLOWED_PORTS=80,443,8443,8080`. The list replaces the default ports, so name every port you use.
  - For every address that worked before, set `WEBHOOK_ALLOW_HTTP=true` and `WEBHOOK_ALLOWED_PORTS=any`.

  Give the same values to a scheduled `ovumcy notify`. Both settings log a warning on every start.
- **A sign-in ends after a time without use**: 30 minutes for an ordinary one, 7 days for one made with "Remember me". Up to v3.0.1 only the full lifetime counted (7 days, and 30 days with "Remember me"); it still applies as well. Owners sign in again and continue. Tell those who are used to staying signed in to tick "Remember me". `SESSION_IDLE_TIMEOUT` and `REMEMBER_ME_IDLE_TIMEOUT` change the limits, and `0` turns one off ([Advanced knobs](#advanced-knobs)); a limit that is off or longer than its default logs a warning on every start. If you raised `REMEMBER_ME_TTL_DAYS` for owners who come by rarely, raise `REMEMBER_ME_IDLE_TIMEOUT` too.
- **A provider tile or a bookmark no longer signs in by itself.** A link to `/auth/oidc/start` in your provider's application list, on another site or in a bookmark now opens the sign-in page, and the sign-in starts with the button there. You have nothing to configure.
- **The calendar feed has a switch, and it may be off after the upgrade.** With `CALENDAR_FEED_ENABLED` unset, the first start looks for a feed link:
  - **Some account has one:** the feed stays on, and every start logs a warning until you choose. Set `true` to keep the feed, or `false` to turn it off for everyone.
  - **No account has one:** the feed is off, and owners cannot create a link until you set `CALENDAR_FEED_ENABLED=true`.

  A server that kept its feed only this way loses it on the first start that recognises a restored backup, or, under `CALENDAR_FEED_FENCE_OPTOUT=true`, on the first start without a usable restore fence; from then on only `true` turns it on. If owners use the feed, set `true` now. A restore clears the links as well, so owners create new ones after it.
- **Restoring an export is stricter.** A day that names a word Ovumcy does not know, such as `"flow": "extreme"`, is left out and counted as ignored; up to v3.0.1 it was saved without that word. Correct the word and restore the file again to add the day. As before, a restore skips a day the account already has, so it does not bring back an earlier version of that day. A script that calls `POST /api/v1/imports/json` must send `Content-Type: application/json`, or it gets `415` ([Import](export.md#import-restore)).
- **A restore gives back every cycle start of the file, and a new start no longer removes one unasked.** Up to v3.0.1 a restore kept one start per period and did not say that it dropped the others, and west of UTC marking a new start could remove the one before it without a question. The upgrade does not bring back a start lost that way: mark it again, or restore a backup that still holds it into an empty account.
  - The question now names every start the new one would replace, uncertain ones included, and is asked again if they change before you answer.
  - A script that marks starts with `replace_existing=true` gets `409` when more than one would be replaced. It must name them in `replace_dates` ([openapi.yaml](openapi.yaml)).
- **An old Settings page no longer puts the previous period start back.** Up to v3.0.1, saving anything in the cycle form from a page opened before the start was changed elsewhere restored the old start, and could remove the newer one from the calendar.
  - A script that sends `last_period_start` works as before. It can also send `last_period_start_shown`, the start it last read, and gets `409` when the stored one has changed since ([openapi.yaml](openapi.yaml)).
- **Reload every Ovumcy page that stayed open during the upgrade.** From 3.1.0 a page says what it showed, and a save is refused when that has changed elsewhere since: days, cycle starts, the days a corrected period start takes along, symptoms (also one renamed since a day form showed it), reminders, webhooks and the calendar link. Nothing is written then, and the message asks to check the current state or to reload. A page with JavaScript keeps what was typed; without it, the message of such a refused day save gives back the note only. When the sign-in has ended meanwhile, for example after 30 minutes without use, that message gives back the whole entry instead: sign in from it in a new tab, return and save, within an hour. If the account's data was cleared meanwhile, the save after the sign-in can be refused, for example because a custom symptom of that entry no longer exists; then only the note comes back. A page left open for longer than an hour gives nothing back ([which refusals do](security/validation-reference.md)).
  - **Known limit, a page that is closed at once.** The dashboard saves about two seconds after the last change, or as the page closes. A save refused then can no longer say so. If a field was hidden in Settings elsewhere and you change it on the older page together with others, then close the page within those seconds, none of these last changes is stored; v3.0.1 left out the hidden field and stored the others. The same goes for a symptom renamed since, a value whose period or temperature was removed elsewhere, and an un-tick that would now clear more days. What was stored before stays. Wait for "Saved" before you close the page.
  - **Known limit, a restart at that moment.** If you change a field again while its save is under way and close the page, and the server restarts between the two saves, the second one is refused and the first value stays; v3.0.1 stored the second. Several server processes on one database, which is unsupported, have the same effect without a restart.
  - A page opened before the upgrade does not say it, so until it is reloaded it still saves the old way.
  - Its settings forms that ask for the password are refused until it is reloaded, and so are the ones that link or unlink a sign-in provider.
  - A script that sends JSON and names none of the new fields works as before ([openapi.yaml](openapi.yaml)).
- **Un-ticking a period day clears only the days its own tick filled.** Up to v3.0.1 it also cleared neighbouring days that another tick had filled, or that were entered by hand in an old version.
  - Which tick filled a day is recorded from 3.1.0 on. A day filled before the upgrade stays, so un-tick such days one by one. The days that setup filled behind the first period start usually still go with it.
  - The question before the un-tick names the number of days it clears.
  - As before, taking a tick back starts those days from scratch: with auto-fill on, ticking the day before fills the following empty days again, the un-ticked one included.
- **Deleting a day says what it hides.** When a day holds data that Settings hides, the question names the kinds, such as notes, and the page's delete is refused if it did not name them. It is refused too when it would remove another number of earlier filled days than the question said. A script that calls `DELETE /api/v1/days/{date}` works as before.
- **New passwords follow other rules.** The rules apply when a password is set; every existing one keeps working.
  - An uppercase letter, a lowercase letter and a digit are no longer required. The minimum is still 8 characters.
  - A common password, or one that contains the product name, a part of the account's email or the host of `PUBLIC_BASE_URL`, is refused.
  - The maximum is 128 characters in any alphabet. It was 72 bytes, which is 36 Cyrillic letters.

  A script that sets passwords through the API gets `password too common` for a refused one and should not check for the old rules. An older release cannot check a password longer than 72 bytes ([Downgrade Caveats](#downgrade-caveats)).
- **`Settings → Account` lists the signed-in devices**, and an owner can sign out one of them or all the others. Signing in again in a browser that was still signed in now ends its earlier session, so a script that copied that session's cookie has to sign in itself.
- **An account holds at most 200 custom symptoms**, hidden ones included. An account that already has more keeps them all and only cannot add another. Its JSON export, which lists them all, does not restore into an empty account, and it moves to another server only with a copy of the database ([Size limits](export.md#size-limits)).
- **An account stores at most 20 000 days**, about 54 years of daily entries. An account that already has more keeps, edits and exports them all, but cannot add a day, and a restore refuses its JSON export: it moves to another server only with a copy of the database ([Size limits](export.md#size-limits)). At the limit the automatic filling of period days stops as well, without a message: the change that started it is saved, the days it would have added are not.
- **A restore still takes a file of at most 16 MiB**, and a long history can reach that before 20 000 days: an export takes about 1 KB a day, and its notes come on top. A larger file is refused whole with `413`. Saving it again without the indentation makes it smaller; a history that stays larger moves to another server only with a copy of the database ([Size limits](export.md#size-limits)).
- **On SQLite, saves take turns.** They are stored one after another, first come, first served. A save that has not had its turn within 60 seconds is refused with `503` and not stored. In ordinary use nobody notices. A script that sends many saves at once should send them one by one, and repeat one that got `503` ([measurements](#concurrency-on-the-sqlite-baseline)).
- **A long export is read while it is sent**, so a day changed during the download may or may not be in the file. A symptom keeps the name it had when the download began. Its audit line is written when the download ends and says how it ended ([logging](security/logging.md)).
- **The next step's two-factor code is no longer accepted.** Owners have nothing to do when the clocks are right. An authenticator whose clock runs ahead of the server's is told the code is invalid for the first seconds of each code, as many as it is ahead; the same code works once the server reaches its step. Set both clocks automatically, or set `TOTP_ACCEPT_NEXT_CODE=true` ([Advanced knobs](#advanced-knobs)).
- **Your own nginx in front of the app:** add `proxy_set_header X-Forwarded-Host $host;` beside the other `proxy_set_header` lines, as the example stacks now do. Without it a visitor can choose the host name that their own sign-in and privacy pages show. Caddy and Traefik need no change.
- **`REQUIRE_TOTP=true`** can now require two-factor sign-in of every account ([Advanced knobs](#advanced-knobs)). It is off by default.
- **New recovery codes are longer**: `OVUM-` plus seven groups of four instead of three. A code you already hold keeps working until it is used or regenerated. An older release refuses a new code as malformed, so after a downgrade, regenerate it in Settings (signed in with the password), or run `ovumcy reset-password <email> --full` for an owner who cannot sign in.
- **A weak key stops a new server, not yours.** A server that has already run starts under its present key whatever it is, with a warning when the key is weak. A script that creates new servers under a repetitive test key needs a random key, or `SECRET_KEY_ALLOW_WEAK=true` ([Advanced knobs](#advanced-knobs)).
- **`SECRET_KEY` can be rotated without losing two-factor secrets and webhook addresses** ([steps](#rotating-the-key-without-losing-stored-fields)). Fields written by this release name their key, and an older release cannot read them, one more reason to keep the backup you take before the upgrade.
- **The warning about a readable key file is now the last start-up line** and gives the commands that fix it ([Key file permissions](#key-file-permissions)).

### Upgrading to 3.0.0

Read this before the first start of v3.0.0. From a release older than v2.5.0, read [upgrade-history.md](upgrade-history.md) as well.

- **Sign-up closes after the first account.** An unset `REGISTRATION_MODE` means `first-owner`. Set `REGISTRATION_MODE=open` to keep sign-up open to anyone; with OIDC enabled, `OIDC_AUTO_PROVISION=true` refuses the start without it.
- **An unsupported `DEFAULT_LANGUAGE` refuses the start.**
- **SSO accepts only an ID token issued to Ovumcy alone.** A provider that adds audiences needs a dedicated client; ZITADEL needs `OIDC_ALLOWED_EXTRA_AUDIENCES` ([docs/oidc.md](oidc.md)).
- **The compose files read the key from `./secrets/ovumcy_secret_key`** (step 3 above).
- **A forced password reset no longer skips the second factor.** After `ovumcy reset-password <email>` an owner with two-factor sign-in enters a code before choosing a new password; for an owner who has lost the authenticator and the recovery code, use `--full`.
- **A restored backup also loses every OIDC identity link and TOTP enrollment**, beside the passwords and sessions, so each owner needs `ovumcy reset-password <email> --full` ([Post-Restore Verification](#post-restore-verification)).
- **The proxy examples no longer expose `/readyz`**, and both probes are rate-limited per client. Point an external monitor at `/healthz`.
- **SQLite database files become `0600`**, so a backup job that runs as another user can no longer read them.
- **API clients**: `/api/v1/*` changes in place. The **Breaking Changes** of the 3.0.0 section in [CHANGELOG.md](../CHANGELOG.md) list each one.

### Upgrading from v2.5.x: field encryption is rebound on start

Three columns hold field-encrypted values: `users.totp_secret`, `users.webhook_url` and `oidc_logout_states.id_token_hint`. Early releases sealed TOTP secrets without binding them to their field and account, and later releases kept reading that format, in every column, through a fallback. v3.0.0 removes the fallback and converts what is left in the TOTP column; the webhook and logout columns were bound from their first sealed release, so an unbound value there is never converted (a webhook is refused and the sign-out drops a hint, as before).

1. **Back up first**: the database **and** the `SECRET_KEY` it was written under. The conversion rewrites the TOTP column in place.
2. **First start.** Before the listener opens, every non-empty ciphertext in those columns is checked. A value that already opens with its binding is skipped; an old-format TOTP value is decrypted once and, if it has its column's shape (a base32 seed), sealed again bound to its row, with a compare-and-set on the value that was read (a write that lands in between wins). Each row is its own write, so an interrupted start leaves a mix and the next start finishes it. The log shows one line per changed column, for example `field encryption: users.totp_secret: 2 row(s) rebound to their account`, with counts only. Nothing is logged about keys, plaintext or ciphertext. A row the pass converts, or refuses as a duplicate or a possible transplant, is logged with its owner id (`field rebind: … owner id=N`), an id and nothing else.
3. **No flag to forget.** The pass runs on every start and decides from the data. A backup restored later with old-format rows is converted on the next start; until then those rows are refused like any value the key cannot open.
   A value that only the key in `SECRET_KEY_PREVIOUS` opens is not converted at a start: `ovumcy reencrypt-fields` does it ([steps](#rotating-the-key-without-losing-stored-fields)).
4. **If the key is wrong** (a changed or rotated `SECRET_KEY`), rows that open under neither format are left byte for byte as they are, never deleted or overwritten, and the start continues with `field encryption: <column>: … N row(s) NOT converted and left untouched`. The affected accounts cannot pass the second factor (TOTP) or receive webhooks, as before. Set the `SECRET_KEY` the data was written under and restart: the rows convert then. Without that key the values cannot be recovered; the account owner re-enrols the second factor or re-saves the webhook endpoint.
   **If the line counts `bound to another account or column (possible transplant)` or `legacy value(s) shared by several accounts`**, the key is healthy: a ciphertext was copied or moved between accounts or columns (a tampered database or a mixed-up backup restore). The pass leaves those rows as they are and the affected accounts cannot use them. A shared legacy value is only refused while every holder keeps it: once all but one holder is cleared, the last one is sealed to its row on the next start (or by the next `ovumcy reencrypt-fields`, when only the previous key opens it), so clear or re-enrol every holder before restarting. Find the rows from the log: each refused row prints `field rebind: <column> NOT converted, … owner id=N`, naming the account holding it. A holder whose own value is bound and valid is named too (`field rebind: <column> value also held by another row, owner id=N`), because it is as much a party to the copy as the legacy row. For every account named, whichever of the copies is the account's own, clear the value and have the owner re-enrol it, because the pass cannot say which holder is genuine: `docker compose exec ovumcy /app/ovumcy reset-password --id <id> --full` clears the second factor, the recovery code, linked OIDC identities and the webhook endpoint and signs the account out, and the owner sets a new password and re-adds what they use (see *Recovering a compromised account* above). If the line also says `not fully searched … probe budget spent`, a transplant among the unclassified rows may be unreported: each such row logs `field rebind: <column> row not fully searched … owner id=N`, and its count is the `unreadable` count on a `users.totp_secret` line and the `not bound to this column and account` count on a webhook or logout-hint line. Treat those accounts the same way. This is a possible tampering signal, not a routine upgrade step.
5. **Rollback.** Restore the backup and follow [Downgrading from v3.0.0 to v2.5.0](#downgrading-from-v300-to-v250). v2.5.0 reads bound ciphertext in all three columns (the binding and the fallback shipped together), but it refuses the upgraded database itself, because v3.0.0 also applies migrations `053` and `054`. Do not downgrade past v2.5.0.

### Downgrading from v3.0.0 to v2.5.0

v3.0.0 applies migrations `053` and `054`, so a v2.5.0 binary refuses the upgraded database (the newer-schema check in [Downgrade Caveats](#downgrade-caveats)): the way back is the backup you took under v2.5.0 before the upgrade. Restoring it is not enough on its own. When v2.5.0 starts on a restored database, its restore fence signs every owner out, revokes every local password and recovery code, clears every webhook endpoint and disarms every calendar feed, but it **keeps every OIDC identity link and every TOTP enrollment the backup holds**. v3.0.0 removes both on a restore; v2.5.0 does not. An SSO link or an authenticator removed after the backup point, after a compromise for instance, would sign in again. Follow every step, in order:

1. **Before you start.** Have the pre-upgrade backup (taken with the server stopped, under v2.5.0) and the `SECRET_KEY` it was written under. For every owner who must sign in through SSO under `OIDC_LOGIN_MODE=oidc_only`, look up the `(issuer, subject)` pair **at the identity provider**. The backup's `oidc_identities` table is not a source for it: it is what is being rolled back.
2. **Isolate external access.** Stop the reverse proxy, or close the port at the firewall, so that nothing but this host reaches the app until step 9. The base compose file listens on `127.0.0.1` unless you changed `HOST_BIND_ADDRESS`; a public stack is reachable until its proxy is stopped. Between steps 5 and 6 the restored OIDC links and authenticators work.
3. **Stop the app and keep the fence volume.** `docker compose down`, without `-v`. Do not remove the `ovumcy_fence` volume and do not restore one from a backup: the marker v3.0.0 left in it is what makes v2.5.0 read the database as a restore.
4. **Restore the pre-upgrade backup.** SQLite: the [Docker Named Volume Restore](#docker-named-volume-restore) block without its final `docker compose up -d`; it writes a rollback copy of the v3.0.0 database first. Postgres: start the database alone first (`docker compose up -d postgres`), then run the native restore in [Backup and Restore Contract](#backup-and-restore-contract), with its rollback dump.
5. **Start v2.5.0.** Set `OVUMCY_IMAGE` to the v2.5.0 tag (or its digest) and use the v2.5.0 compose file. That file mounts no `secrets:` block and reads the key from `.env` only: if v3.0.0 read it from `./secrets/ovumcy_secret_key`, put that same key back into `.env` as `SECRET_KEY` (or uncomment the file's secret mount and set `SECRET_KEY_FILE=/run/secrets/ovumcy_secret_key` in `.env`). Without it v2.5.0 finds no key and refuses to start. Then run `docker compose up -d`. The startup log carries `this database is not the one this instance last wrote` with its counts. If that line is missing, no change the fence records was made after the backup; go on all the same, because the next step does not depend on it.
6. **Re-revoke every account.** `docker compose exec ovumcy /app/ovumcy users list` names the accounts. For each one run `docker compose exec ovumcy /app/ovumcy reset-password --id <id> --full`; it prompts for a temporary password ([Running the operator CLI against the container](#running-the-operator-cli-against-the-container)). It must print `Two-factor sign-in, the recovery code, any linked OIDC identities and the webhook endpoint were removed.` A run that prints `Kept:` was made without `--full`: run it again with it. Both `reset-password` and `link-oidc-identity` take the account as `<email>` or as `--id <id>`.
7. **Re-link SSO, under `oidc_only` only.** For each owner from step 1: `docker compose exec ovumcy /app/ovumcy link-oidc-identity --id <id> --issuer <issuer> --subject <subject>`. The owner's first SSO sign-in after the `--full` reset and the re-link lands on `/reset-password`: the reset left a forced password change, which the owner finishes there. Under `hybrid` or `local` the owner signs in with the temporary password, sets a new one, then re-links SSO and re-enrolls TOTP from Settings.
8. **Verify the links and the second factors — before step 9.** The only `oidc_identities` rows are the ones step 7 created, and the second query returns no account. Run it before any owner signs in: finishing the forced change mints a new recovery code, so after that the second query lists the account again, and that is expected.
   - Postgres: `docker compose exec -T postgres sh -lc 'psql -U "$POSTGRES_USER" "$POSTGRES_DB" -c "SELECT user_id, issuer, subject FROM oidc_identities ORDER BY user_id" -c "SELECT id FROM users WHERE totp_enabled OR length(recovery_code_hash) > 0"'`
   - SQLite, with the app stopped (`docker compose stop ovumcy`), on a copy so the query stays off the live files: `docker run --rm -v ovumcy_data:/data:ro alpine:3.24.1 sh -euc 'apk add --no-cache sqlite >/dev/null; mkdir /tmp/c; cp /data/ovumcy.db* /tmp/c/; sqlite3 /tmp/c/ovumcy.db "SELECT user_id, issuer, subject FROM oidc_identities ORDER BY user_id; SELECT id FROM users WHERE totp_enabled = 1 OR length(recovery_code_hash) > 0;"'`, then `docker compose start ovumcy`.

   A row you did not create, or any id from the second query, means step 6 missed that account: repeat it for that id and verify again.
9. **Reopen access.** Start the proxy, hand each owner their temporary password, and tell them to generate a new calendar-feed subscribe URL. Then run [Post-Restore Verification](#post-restore-verification) steps 4 and 5.

Data written under v3.0.0 after the backup is not carried back; it stays in the rollback copy from step 4. A later return to v3.0.0 is an ordinary upgrade from v2.5.0.

### Downgrade Caveats

Migrations are forward-only. There is no `down.sql` and no automated rollback path.

**A downgrade is refused rather than allowed to run quietly.** A start whose database records migrations the binary does not carry ends with `refusing to start against a newer schema: the database records migration(s) … as applied`, naming them and the newest one the binary knows. No migration runs and no stored data changes; at most the list of applied migrations gets checksums it lacked. Start the newer release again, or restore a backup taken before the upgrade. The check lives **in the binary being started**, and releases older than v2.0.0 do not have it.

An additive migration (`ALTER TABLE ... ADD COLUMN ... NOT NULL DEFAULT ...`, `CREATE TABLE IF NOT EXISTS ...`) is otherwise harmless in itself: an older binary ignores columns and tables it does not know. The cases that warrant operator attention are below; entries for migrations that shipped before v3.0.0 (up to `052`) are in [upgrade-history.md](upgrade-history.md#downgrading-past-a-migration-older-than-053).

#### What a rollback does to sign-ins

A rollback restores the backup you took before the upgrade, and v3.0.x compares a restored database with its [restore fence](#calendar-feed-restore-fence), as later releases do. If something the fence records has changed since that backup, the start logs `this database is not the one this instance last wrote` and removes **every** owner's password, recovery code, provider link, two-factor sign-in, webhook address and calendar feed link. The health data stays.

One change on one account is enough: a sign-up, a sign-out, a changed or reset password, a new recovery code, two-factor sign-in turned on or off, a provider linked or unlinked, a changed email, a device signed out in Settings, a webhook saved or removed, a feed link created or withdrawn, an erasure. So is a start with `CALENDAR_FEED_ENABLED=false` that turned off a feed in use.

Plan for it: tell the owners, and after the start run `ovumcy reset-password --id <id> --full` for each account that `ovumcy users list` names. Under `OIDC_LOGIN_MODE=oidc_only` also link the identity again ([Post-Restore Verification](#post-restore-verification), step 9). If the log line is missing, nothing was removed, and owners sign in with what they had when the backup was made. Going back to v2.5.0 is different: follow [its own steps](#downgrading-from-v300-to-v250).

#### By migration and stored format

- **Migration `053_webhook_last_failure.sql` (v3.0.0) is additive.** Its two columns record the
  last failed webhook delivery and its coarse reason, shown in Settings. v2.5.0 refuses a database
  this release has migrated, so a downgrade means restoring the pre-upgrade backup, which has no
  such columns and loses nothing an owner typed. Deleting the `053` row from `schema_migrations` by
  hand instead is not a supported downgrade: v2.5.0 neither writes nor clears the columns, so a
  failure recorded before the downgrade is shown again after the re-upgrade, even for an endpoint
  changed in between, until the next accepted delivery clears it.
- **Migration `054_operator_actions.sql` (v3.0.0) is additive.** Its table journals state-changing
  operator commands so the next server start reports them. A downgrade restores the pre-upgrade
  backup, which has no journal. v2.5.0's commands write no rows, so after a later re-upgrade the
  first start does not report what the command line changed while v2.5.0 ran: read your own
  record of those commands instead.
- **Migration `055_auth_sessions.sql` is additive.** Its table registers every issued
  session so Settings can list and end signed-in devices. v3.0.1 refuses a database that
  records it, so a downgrade is the pre-upgrade backup like the entries above. That backup has no
  such table, and v3.0.1 keeps no list of devices: one signed out in Settings after the backup is
  accepted again until its token expires, unless the start removed every sign-in
  ([What a rollback does to sign-ins](#what-a-rollback-does-to-sign-ins)). A later re-upgrade starts
  with an empty list and registers each session when it is next seen, such a device included. Treat a
  downgrade as a reason to sign every owner out: run `ovumcy reset-password --id <id> --full` for
  each account, as in the entry below.
- **Migration `056_remove_links_without_account.sql` deletes rows.** On SQLite it removes the
  provider links (`oidc_identities`) whose account no longer exists, and nothing else: no account,
  no health entry and no link of an existing account. On PostgreSQL there is nothing to remove. The
  person behind such a link is treated as new by the next sign-in with that provider, and gets an
  account only where a new person would. A removed link comes back only from a backup taken before
  the upgrade. v3.1.0 refuses a database that records the migration, so a downgrade is the
  pre-upgrade backup like the entries above, and the next upgrade removes the links in it again.
- **v3.0.x and older cannot check a password longer than 72 bytes** (72 Latin letters, 36 Cyrillic
  ones). Later releases accept up to 128 characters and store such a password in a form older ones
  refuse as a wrong password. A downgrade is the pre-upgrade backup like the entries above, and
  that backup holds the passwords as they were before the upgrade. They work only if the start did
  not remove them ([What a rollback does to sign-ins](#what-a-rollback-does-to-sign-ins)). If an
  older binary does run against a newer database, only the owners of
  such long passwords are locked out, and `/forgot-password` does not help them because it asks for
  the password too: run `ovumcy reset-password --id <id>`. Shorter passwords are stored as before.
- **v3.0.x and older cannot read a stored field that names its key.** Later releases write two-factor
  secrets, webhook addresses and provider logout hints in a form that names the key: each one when it
  is next saved, and all of them after `ovumcy reencrypt-fields`. A downgrade is the pre-upgrade
  backup like the entries above, and that backup holds the older form, which is of use only if the
  start did not remove those fields
  ([What a rollback does to sign-ins](#what-a-rollback-does-to-sign-ins)). If `SECRET_KEY` was rotated
  since, start the older release with the key that belongs to the backup. If an older binary does run
  against a newer database, an owner with such a two-factor secret is refused at sign-in and a webhook
  stored that way gets no reminders: run `ovumcy reset-password --id <id> --full` for that owner, who
  then sets up two-factor sign-in and the webhook again.
- **v3.0.x and older refuse a recovery code of the longer form** (`OVUM-` plus seven groups of four) as
  malformed. The pre-upgrade backup holds the codes as they were before the upgrade, so each owner
  needs the code they had then, not a newer one, and none works if the start removed them
  ([What a rollback does to sign-ins](#what-a-rollback-does-to-sign-ins)). If an older binary does
  run against a newer database,
  an owner who can sign in creates a new code in Settings; for one who cannot, run
  `ovumcy reset-password --id <id> --full`.
- **A restore under v2.5.0 keeps OIDC links and TOTP enrollments (v3.0.0 removes them).** The
  v3.0.0 restore fence deletes every OIDC identity link and clears every TOTP enrollment on the
  start that detects a restore; v2.5.0's fence revokes sessions, local passwords, recovery codes
  and webhook endpoints only. A downgrade is a restore under v2.5.0, so a link or an authenticator
  removed after the backup point comes back. This is the step that closes it: run
  `ovumcy reset-password --id <id> --full` for every account and verify the links, as in
  [Downgrading from v3.0.0 to v2.5.0](#downgrading-from-v300-to-v250) steps 6–8, before external
  access is reopened. The same holds for any later restore made while v2.5.0 runs.
- **A release without `CALENDAR_FEED_ENABLED` serves every stored feed link.** v3.0.x and older
  ignore the variable, so links that answer `404` while the feed is off work again under them. If
  the feed is off to contain a leaked link, have the owners withdraw their links in Settings before
  you downgrade, or run `ovumcy reset-password --id <id>` for an owner who cannot: a reset clears
  the link too.
- **The migration checksum column is not a migration, and an older binary ignores it.** From v3.0.0 on, `schema_migrations` carries a `checksum` per applied migration, and the server refuses to start when a migration it ships is recorded with different content (`migration NNN is recorded as applied with checksum …`); nothing is executed when it refuses. The first start adds the column and records the shipped checksum on every existing row. An older binary leaves the column empty on the rows it adds, and the next start of this release fills them the same way, so a downgrade and re-upgrade is safe. The refusal means the database was migrated by a build whose migration files differ from this release's — a self-built image from modified sources, or a restore taken under such a build: start the release that applied it, or restore a backup taken under an official release. Every migration also runs under a lock (a Postgres advisory lock; on SQLite, the database write lock), so two instances started at once against one database apply each migration once.

If you need to downgrade through a migration above, restore the database from a backup taken before that migration was applied. An entry that is a one-shot pass rather than a migration states its own remedy, which is weaker — its bullet says whether a restore is needed at all. Keep an "upgrade-paired" backup file alongside the image-tag bump in your runbook so a rollback in either direction is a single restore-from-backup step.

## Duplicate rows that refuse a migration

A log line that names `019_canonicalize_date_fields_utc.sql` has its own steps: [Two entries for one day](#two-entries-for-one-day-from-v093-or-older).

A migration that adds a **unique** index checks first, and refuses if the database already holds rows the index cannot cover. It names every conflicting group, rolls its own transaction back so that migration writes nothing, and ends the start. Migrations apply one at a time, each in its own transaction, so the ones ordered before it in the same start have already committed and stay applied. That refusal is the safe outcome — the only ways to make room would be to delete or merge somebody's rows, and a schema change is not consent to do either — but it does mean the instance stays down until you resolve it.

The startup log line looks like this:

```
refusing migration 037_symptom_name_uniqueness.sql: table symptom_types already
holds rows that unique index idx_symptom_types_user_name_unique on (user_id,
lower(name)) cannot cover ...
```

Resolve it **offline**. There is no running application to fix the data in — this refusal is what stopped it — and every other operator subcommand opens the database the same way and meets the same refusal. The `repair` subcommand is the exception: it opens the database without applying migrations, so it can reach exactly the state that is stuck.

`ovumcy repair` on its own lists the repairs the binary carries. Each one inspects and reports by default and changes nothing until `--apply`.

### Repairing duplicate symptom names

1. **Stop the service.** The container restarts on its own otherwise, and a repair must not run beside a boot attempt.

```bash
docker compose stop ovumcy
```

2. **Back up the database.** Follow [Docker Named Volume Backup](#docker-named-volume-backup). This step is not optional: the repair removes rows, and there is no undo other than this archive.

3. **Inspect.** This changes nothing and prints the plan — which symptom each account keeps and which rows fold into it:

```bash
docker compose run --rm ovumcy /app/ovumcy repair symptom-names
```

It exits non-zero while duplicates remain, so an upgrade script can gate on it. Read the plan before the next step.

4. **Apply.** For each group the kept symptom absorbs the others: every day log that named an absorbed symptom is re-pointed at the kept one first, in the same transaction that removes the rows, so no day loses what the owner recorded and a day that named both ends up naming one:

```bash
docker compose run --rm ovumcy /app/ovumcy repair symptom-names --apply
```

5. **Start the service** and confirm the migration applied:

```bash
docker compose up -d
docker compose logs ovumcy | tail -n 40
```

Running the repair a second time finds nothing and reports so, which is also what a partly-failed run leaves behind — the merge is one transaction, so a failure changes nothing and can simply be repeated.

What the repair does **not** do: it never edits a name, and it never chooses between two different symptoms. It only collapses rows an account holds under the *same* name, which is a state a normal request could never have produced. The kept row is the one still reachable by the owner — an active row before an archived one, a built-in before a custom one, and the oldest of what remains. That order matters because a built-in symptom cannot be renamed, hidden or removed from Settings, so leaving a second built-in behind would leave the owner a duplicate in the day-entry picker with no way to clear it.

One caveat if you ever move a SQLite instance to Postgres. The index folds names with the database's own `lower()`, and so does this repair — which is what makes one command correct on either engine. But the two engines do not fold alike: PostgreSQL folds by locale, SQLite folds ASCII only. Two symptom names differing only in the case of a non-ASCII letter are therefore one name to PostgreSQL and two to SQLite, so a database this repair reports clean on SQLite can still refuse the migration once its rows are in PostgreSQL. Run the inspection again after the import, before you conclude the move went through.

For the Postgres stacks, run the same commands from the example stack's directory; `docker compose run` starts the database container the app depends on.

If you run the binary outside compose, the command is the same with the same `DB_DRIVER`/`DB_PATH` (or `DATABASE_URL`) environment the server uses. It needs no `SECRET_KEY` and does not touch the calendar-feed fence. Get the path wrong and it says so, naming the path, and creates nothing there.

### Two entries for one day, from v0.9.3 or older

SQLite only. v0.9.3 and older stored a day together with the time zone of the browser. An owner who recorded a day, moved to another time zone and opened the same day again could find it empty and record it a second time. The database then holds two entries for that day, and newer releases keep one entry per day. The first start of a newer release stops, every time, with a log line that contains both of these parts:

```
execute migration 019_canonicalize_date_fields_utc.sql ... duplicated key not allowed
```

Both entries are still there: the refused start changes no day, and v0.9.3 still starts on this database. There is no command that joins the two, because only the owner can say what belongs to that day. The owner joins them in the old release, then you upgrade again.

1. **Stop the service** with `docker compose stop ovumcy` and **back up the database** ([Docker Named Volume Backup](#docker-named-volume-backup)).

2. **List the days that have more than one entry.** The query reads a copy and prints one line for each such day: the account, the day, and the offset from UTC to use in step 5. It prints nothing of what the owner recorded:

```bash
docker run --rm -v ovumcy_data:/data:ro alpine:3.24.1 sh -euc 'apk add --no-cache sqlite >/dev/null; mkdir /tmp/c; cp /data/ovumcy.db* /tmp/c/; sqlite3 /tmp/c/ovumcy.db "SELECT u.email, substr(a.date, 1, 10) AS day, (SELECT min(substr(n.date, 20)) FROM daily_logs n WHERE n.user_id = a.user_id AND substr(n.date, 1, 10) IN (substr(a.date, 1, 10), date(julianday(substr(a.date, 1, 10)) + 1))) FROM daily_logs a JOIN users u ON u.id = a.user_id GROUP BY u.id, day HAVING count(*) > 1 ORDER BY u.email, day"'
```

```
owner@example.com|2026-02-10|+01:00
```

3. **Start the old release again**, with the compose file and the settings it ran with.

4. **The owner exports everything.** First set the device to a time zone that had the offset of the owner's first line on that day (`+01:00` above, for example Berlin in winter), and open Ovumcy once, so that it notices the change: with a later offset the file can miss an entry of the first recorded day. Then choose **Settings**, **Export Data**, **All time**, **Export as JSON**. The file holds every entry of a listed day, one after another under the same date. Check that each listed day is there at least twice, and keep the file. It does not say on which day a cycle starts.

5. **The owner replaces the entries of each listed day with one**, in the order of the list, the earliest day first:
   - Set the device to a time zone that had the offset of that line on that day. Open Ovumcy once again, then open the day in the calendar.
   - Choose **Edit entry**, then **Delete entry**, and confirm. This removes all entries of that day. If the day reads "No record was kept", the entry it shows is empty and has no such button: choose **Add entry**, type a word into the notes, save, and delete it then.
   - Choose **Add entry**, put in what the file holds for that day, and save. If a cycle starts on this day, choose **Mark new cycle start**.

   Use the offset of the line and no other. The old release compares a day together with its offset, so with a later offset the same button can also delete the entry of the next day.

   When all days are done, export once more and compare the two files: only the listed days may differ.

6. **Run the query of step 2 again**, with the service stopped. It must print nothing.

7. **Upgrade** as in [Safe Upgrade Procedure](#safe-upgrade-procedure), with a new backup.

## Troubleshooting Baseline

Use this order when something looks wrong:

1. Check container state:

```bash
docker compose ps
```

2. Check container logs:

```bash
docker compose logs --tail=200 ovumcy
```

3. Check the health endpoint that matches your deployment mode:

```bash
# Public reverse-proxy stack
curl -fsS https://your-domain.example/healthz

# Local/private base compose path
curl -fsS http://127.0.0.1:8080/healthz
```

4. If the public reverse-proxy URL fails but `docker compose ps` shows `ovumcy` healthy, inspect the proxy configuration, certificate mounts, and DNS first.
5. If the app is not healthy, inspect environment variables, permissions on the persistent volume, and the current image tag before changing application data.
6. For the Postgres reverse-proxy variants, also confirm `docker compose ps` shows `postgres` healthy before debugging proxy behavior.

Typical failure split:

- App issue: container exits, the container healthcheck fails, or `/healthz` fails inside the intended deployment path.
- Config issue: startup logs show invalid env values or trusted-proxy configuration errors. Most invalid values fall back to the
  documented default and the container keeps running; an unparseable security toggle or `TRUSTED_PROXIES` entry, an
  unsupported `DEFAULT_LANGUAGE`, a refused OIDC or registration combination, or an unusable fence exits instead, with
  the last log line naming the key and the reason.
- Operator commands: after CLI use, the next start prints one `operator action:` line per state-changing command (at most
  50 per start, the rest on later starts). A line you do not recognise means someone else ran the CLI.
- Proxy issue: `ovumcy` is healthy, but public requests fail, loop, or lose the real client IP.

### Volume permissions, Podman and SELinux

The app runs as uid `10001` and must be able to **write** both `/app/data` and `/app/fence`. Reading alone is not
enough. At startup the app makes a test write to the database and writes the fence file back. If either write fails,
it refuses to start and names the path. Older releases started anyway, and then every webhook, calendar-feed,
sign-out and password save failed with a generic error.

- **Named volumes** (the bundled compose files) take their owner from the image and need nothing extra, unless
  you copy files into them yourself (last point).
- **Host directories** (bind mounts) must be owned by the container's uid `10001`. Under rootless Podman,
  `:U` sets that ownership for you. On an SELinux host such as Fedora or RHEL, the directory also needs a
  container label (`:Z`):

  ```bash
  podman run ... -v ./data:/app/data:Z,U -v ./fence:/app/fence:Z,U ...
  ```

- **Mount `/app/fence` as a directory, never as a single file.** The fence is replaced with a rename inside
  that directory, and a file bind-mounted over itself cannot be renamed.
- **A backup restored as root** leaves files the app can read but not write. Give them back to uid `10001`
  before you start the app (`podman unshare chown -R 10001:10001 <dir>` under rootless Podman).
- **A database put back with `docker cp`** does not belong to uid `10001` either: the copied file is owned by root
  or by a user of the host. Prefer [Docker Named Volume Restore](#docker-named-volume-restore), which keeps the owner
  and empties the volume first. `docker cp` empties nothing, so an `ovumcy.db-wal` or `ovumcy.db-shm` of the
  replaced database can stay beside the new file. If you have used it, keep the app stopped, make sure
  that neither of the two is left from the old database, and set the owner (with your stack's volume name):

  ```bash
  docker run --rm -v ovumcy_data:/data alpine:3.24.1 chown -R 10001:10001 /data
  ```

### `431 Request Header Fields Too Large`

The whole **head** of a request — start line plus every header, cookies included — must fit in a
16 KB read buffer (4 KB up to v3.0.1). `REQUEST_HEADERS_MAX_BYTES` changes the limit.

Two causes, told apart by who is affected:

- **Every browser, since a proxy was put in front:** the proxy adds large headers to each request. See
  [Behind a forward-auth proxy](#behind-a-forward-auth-proxy) below.
- **One browser, while others load the same page:** the cookies that browser has accumulated for the
  domain. Clearing them fixes it immediately, which is also how you confirm the diagnosis.

A normal signed-in request carries about **450 B** of Ovumcy cookies (measured from the running app
on 2026-07-25, against v1.9.2: `ovumcy_auth` 350 B, `ovumcy_csrf` 55 B, plus the language and
timezone cookies). Cookie payloads change with the code, so treat every byte count in this section
as that dated measurement rather than a current fact. The largest single
cookies are `ovumcy_oidc_stepup` at 514 B, `ovumcy_reset_password` at 460 B and `ovumcy_auth` — the
three that carry a signed token or a password hash.

Summing **every** cookie the app can define reaches roughly 2.9 KB, and a browser's own headers add
0.6–1.2 KB: about a quarter of the default limit, and close to the lowest value the setting takes.
That total is arithmetic rather than a reachable state: the transient cookies in it are mutually
exclusive by lifecycle — a password-reset cookie and a 2FA-setup cookie never coexist — and the OIDC
flow cookies are each `Path`-scoped to the one endpoint that consumes them, so none of them rides on
an ordinary page request at all:
`ovumcy_oidc_auth` and `ovumcy_oidc_stepup` on `/auth/oidc/callback`, and `ovumcy_oidc_logout_bridge`
on `/auth/oidc/logout`. Their binder, `ovumcy_oidc_binder`, is the one OIDC cookie at `/`: about 200
bytes with its name, present for 30 minutes after an OIDC sign-in, step-up or sign-out starts. Ovumcy on
its own therefore stays far below the buffer in every state a real flow produces.

It becomes reachable when **something else on the same domain** contributes cookies or headers:
analytics, a CDN or bot-management cookie such as Cloudflare's `__cf_bm`, another application sharing
the registrable domain, or a proxy that injects a large header block. Those ride along on every
request to Ovumcy and consume the same budget.

**What you will see.** The client receives `431` carrying the standard error envelope with the stable
key `request_headers_too_large` — so a browser shows the JSON body rather than a styled page, since
the request never reached the point where a page could be rendered. The server logs one explicit line:

```
request rejected: 431 request header fields too large — the request head did not fit the server read buffer
```

The request log writes no entry of its own for it: the head never parsed, so there is no method or
path to log, and the line above is the one record of the user's `431`. A head that fails to parse for
another reason logs `request rejected: <status> — the request head did not parse`, and an answer the
server gives before routing (an unknown method `501`, too many trailer names `431`) logs
`request rejected before routing: <status>`.

When one browser is affected, confirm the cause by having that user clear cookies for the domain, or
open a private window: if the request then succeeds, its cookies were over budget. Serving Ovumcy on
its own hostname, rather than sharing one with other cookie-setting services, keeps it clear of the
limit.

Raising the header buffer on your reverse proxy will not help: the refusal above comes from the app,
after the proxy has already accepted the request.

#### Behind a forward-auth proxy

A proxy that signs people in before the app (Authentik, Authelia or Pangolin in front of Caddy, nginx
or Traefik) can add identity headers to every request: a signed token, a group list. Ovumcy reads none
of them. The default limit has room for a usual set. If every request still answers `431`:

1. Stop the proxy from forwarding the identity headers to Ovumcy, if it lets you. This costs nothing
   and keeps identity data out of the app.
2. Otherwise raise `REQUEST_HEADERS_MAX_BYTES`, for example to `32768`, and restart. It takes a whole
   number of bytes from `4096` to `65536`; any other value refuses the boot. The server keeps a buffer
   of this size for each open connection, idle ones included, and up to two more copies of the headers
   the connection has sent. So 1000 open connections take from 16 MB to about 48 MB at the default,
   and from 64 MB to about 192 MB at the maximum: raise it only as far as needed. A value above the
   default prints a line on every start.

### An account cannot sign in after upgrading: email stored in a legacy form

Registration and sign-in used to accept a full RFC 5322 form (`jane doe <jane@example.com>`) and store it verbatim; sign-in input is now normalized to the bare address only, so such stored rows would never match again. The first boot after upgrading repairs them automatically: each is rewritten to its bare parsed address, and the startup log reports `auth email repair: N stored email(s) rewritten to their bare address`.

Two cases are left untouched, counted in the same log line, and cannot sign in until you repair them:

- another account already answers to the same bare address (two accounts on one mailbox — previously possible because the duplicate check compared stored forms): an account whose stored value already reads as that bare address (ignoring case and surrounding spaces) keeps it whatever its age; when only decorated forms share the address, the oldest of them is rewritten and keeps it, and each later one is a leftover;
- the stored value cannot be reduced to a plain address at all (for example a quoted local part).

**Repair by id, never by address.** `ovumcy users list` prints the id beside the stored value, and the id is the only handle that reaches such a row: the stored string is a form sign-in normalization refuses outright, so no address-taking command accepts it, and its bare address resolves the *other* account — the one that kept the address. A `users delete` typed with that address in front of you would erase the wrong account's entire health record, and a `reset-password` typed with it would reset a stranger's password instead of the locked-out account's. `reset-password --id <id>` reaches the leftover row the same way `users set-email --id` and `users delete --id` do, and refuses (naming the ids) if a bare address you try instead still matches more than one row.

```bash
docker compose exec ovumcy /app/ovumcy users list
docker compose exec ovumcy /app/ovumcy users set-email --id 7 jane.doe@example.com
```

`set-email` moves exactly that one account, and nothing else. The new address is validated by the same rule a sign-in input is normalized under (a bare address, no display name or angle brackets), it is refused if another account already answers to it, and it is written under a compare-and-set on the value `users list` showed — so a row that changed in between is reported instead of overwritten. The account's health record is untouched. Its active sessions are all signed out, because the address *is* the login identity, and the owner signs in with the new address and their existing password. Confirm the repair the same way you found it: `ovumcy users list` shows the new address, and the owner can sign in.

Delete only an account that is genuinely surplus, and delete it by id too — the confirmation then quotes the exact stored address, id and role before anything is erased:

```bash
docker compose exec ovumcy /app/ovumcy users delete --id 7
```

That erasure is permanent and takes the account's whole health record with it; there is no undo short of restoring a backup. The command also revokes the account's calendar feed, so it confirms the server's own restore fence before it deletes anything — the [`docker compose exec`](#running-the-operator-cli-against-the-container) form above already reaches it; a server that has never started with `CALENDAR_FEED_FENCE_PATH` configured refuses this command too, until it has been started once with a writable fence.

On an OIDC instance, an account is matched to the provider by its stored address only until its first sign-in links issuer and subject; after that the link resolves it. Re-homing an account that is already linked therefore keeps its OIDC login working. The old address becomes free — and with auto-provisioning enabled, a later sign-in under it creates a **new empty account** rather than reaching the re-homed one.

### The server exits during startup instead of coming up

Read the last line first: a start that ends with `refusing migration ...` is not one of the cases below. That is a migration declining to run against data it cannot cover, before any of these passes exists, and it is resolved with the instance down — [Duplicate rows that refuse a migration](#duplicate-rows-that-refuse-a-migration).

A start that ends with `gave up waiting for a database lock ...` met a lock another process kept: a second Ovumcy start or command, a backup job, or a `psql` or `sqlite3` session left in an open transaction. Migration work waits up to two minutes for each such lock, then rolls its step back; migrations recorded before it stay applied. The limit covers only the waiting, never a migration that is running, so a slow migration is not cut off. Let the other process finish, or end it, and start again. A stricter `lock_timeout` set on the PostgreSQL role or in `DATABASE_URL` stays in force.

Nine passes run on every start, after the migrations and before the server begins serving: a schema check, a database write probe, the operator-journal report, the restore fence, the calendar-feed key-rotation check, the auth-email repair described above, the field-encryption rebind, the luteal-phase recompute and the session-epoch load. Each pass is allowed **five minutes** end to end — not per query, so a pass making many individually fast queries can still reach it — after which a database that accepts the connection and then stops responding ends the start with an error naming the pass, instead of leaving the process alive, silent and not listening.

The log line names the pass and carries the storage error underneath it — typically `context deadline exceeded`, though the exact wording comes from the database driver and a Postgres server cancelling an in-flight statement may word it differently.

Five minutes is roughly two orders of magnitude above what these passes cost on a healthy instance, so reaching it means storage is stuck rather than slow. Check the database first: for SQLite, whether another process still holds the file (a stray container, a backup job, a copy in progress); for Postgres, whether the endpoint is accepting connections and then stalling.

A start cut short this way loses nothing, but not because the pass stopped cleanly — it stops wherever it was, and the accounts it had already reached stay changed. What makes that safe is that every change a pass makes is one it would make again, and the marker that would stop it from running next time is written only after a complete pass. So the interrupted pass simply runs again on the next start, re-reaches the rows it already fixed, agrees with them, and finishes the rest.

All but two end the start on failure, deliberately: a calendar feed left armed after a key rotation, or an account left unable to sign in, is worse than an instance that refuses to come up. The operator-journal report and the luteal-phase recompute do not. The first logs `operator journal: …` and keeps its rows for the next start; the second logs `luteal-phase recompute failed … (retried on the next start)`, because it maintains a derived cache with a safe fallback. A count that repeats across starts there is a durable fault worth investigating rather than a transient one to wait out.

Because the budget is per pass and the passes are sequential, the worst case for the start as a whole is forty-five minutes. Size a container healthcheck start period or a deployment timeout against that, not against five.

## Common Operator Scenarios

- Moving from local/private to public HTTPS:
  start from the dedicated Caddy, Nginx or Traefik example stack, then migrate your existing SQLite volume into that stack instead of exposing the base compose app port directly.
  Stop the old stack first and have the new one mount the same `ovumcy_data` **and** `ovumcy_fence` volumes (give both
  that `name:` in its top-level `volumes:` block) with the same key. The old database beside a new, empty fence volume
  reads as a restore: every password, SSO link and second factor is revoked.
- Sign-in returns to the login page, or answers `Forbidden`, on an `http://` address:
  the browser drops the cookies because `COOKIE_SECURE` is on, which is also what unset means. Set `COOKIE_SECURE=false`
  and restart, or serve the app over HTTPS.
- Changing the proxy subnet or host:
  update the Docker subnet or proxy IP and `TRUSTED_PROXIES` together; treating only one side as changed is a common source of broken real-client IP handling.
- Running the proxy outside the app's compose stack (an existing Caddy, Nginx or Traefik on the host, or on another machine; for a Traefik container that shares a Docker network with the app, see [Using an Existing Traefik](#using-an-existing-traefik)):
  `TRUSTED_PROXIES` must list the address the proxy's requests arrive from as the container sees it. For a proxy on the
  Docker host that is the bridge gateway of the app's network (often `172.17.0.1` or `172.18.0.1`; `docker network inspect
  <network>` shows it as `Gateway`), not the host's LAN IP that the proxy forwards to. If that address is not trusted, the
  app ignores the proxy's `X-Forwarded-Proto: https`, sees the request as plain HTTP, and the CSRF check refuses every
  sign-in, registration and form with `Forbidden` while the log records `action="csrf" outcome="denied" ...
  reason="invalid referer"`. Trust the gateway address (or the network's subnet) and the same requests succeed.
- Rotating the application secret:
  treat it as planned maintenance; active sessions and sealed cookies will stop working, which is expected — and that is only the visible tip. The steps that keep 2FA secrets and stored webhook URLs readable, and the full per-domain impact, live in [Secret Handling and Rotation](#secret-handling-and-rotation).
- Seeing healthy containers but a failing public URL:
  check DNS, certificate mounts, and proxy config before changing application data or restoring backups.

## Advanced Deployment Path

The advanced path is still self-hosted, single-instance Ovumcy. It is for operators who want stronger operational discipline without changing the product model, introducing multi-tenant hosting, or moving beyond the SQLite baseline without inventing unsupported storage behavior.

Use it only after the baseline path is already stable.

Recommended advanced practices:

- Build on the baseline backup contract above with an off-host copy and periodic restore drills into an isolated temporary stack; see [Backup and Restore Contract](#backup-and-restore-contract) for the restore/verification steps. Drill into a **populated** stack, not a fresh empty one. Restoring into an empty database is the one case where a broken restore procedure still looks correct, so a drill that starts from nothing passes whether or not the procedure works. Most real recoveries are not that case: partial loss, a bad import, a rollback to yesterday's state all restore over a database that still holds data. Restore the backup, use the instance until its contents have visibly drifted from the dump, then restore the same backup over it and finish with [Post-Restore Verification](#post-restore-verification), step 5 included.
- Restrict Docker, shell, and filesystem access so that only a small number of administrators can read `.env`, logs, the SQLite volume, or backup archives.
- Rotate or ship logs to a private operator-controlled sink, and keep retention short enough that routine diagnostics do not become a second long-term data store.
- Monitor host disk space, backup-job success, container health, and the last known-good image tag so upgrades and restores remain predictable.
- Keep public exposure narrow: only the reverse proxy should publish host ports, and firewall rules should match that design instead of relying on the app container to be unreachable by accident.

Optional Postgres is part of this advanced path, not the baseline:

- Set `DB_DRIVER=postgres` and provide `DATABASE_URL`.
- Keep SQLite as the default unless you actively want an operator-managed database service.
- The repository's SQLite backup/restore runbook does not apply to Postgres; use native Postgres backup tooling and restore drills instead, including for the bundled local/private Postgres stack.
- Use the bundled local/private Postgres stack under `docs/examples/postgres/` when you want an official advanced deployment path without designing your own database compose topology first.
- Use the dedicated Postgres reverse-proxy stacks under `docs/examples/reverse-proxy/*-postgres/` when you need the preferred public self-hosted exposure model with Postgres.
- Existing SQLite deployments are not auto-migrated. A PostgreSQL deployment is a separate runtime choice unless and until a dedicated migration tool is introduced.

This guide does not define an advanced managed platform. It still assumes one private deployment, operator-managed infrastructure, and the existing SQLite application contract.

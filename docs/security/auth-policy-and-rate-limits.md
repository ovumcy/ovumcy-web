# Password & Auth Policy, Rate Limits

_Part of the [Ovumcy security policy](../../SECURITY.md)._

## Password & Auth Policy

**Local passwords:**

- Minimum length: 8 Unicode code points, and still 8 with the padding at either end set aside. Padding is whatever shows nothing: whitespace, control and format characters (the zero-width ones among them), the other code points Unicode tells renderers to ignore, and the braille blank. Inside a password these characters count like any other.
- Maximum length: 128 Unicode code points, the same for every alphabet (an emoji can be several code points). It is far above bcrypt's own limit of 72 bytes, which *Storage* below deals with. Longer submissions fail validation on every password-accepting flow with a stable `password too long` error (`ErrPasswordTooLong`, message key `auth.error.password_too_long`), kept separate from the weak-password error because shortening the password is the only fix; the length check runs before the list and context-word checks.
- No composition rule: no uppercase, lowercase, digit or symbol is required, and no character that can be typed is refused; a NUL character is, with `weak password`, where a password is set (`ValidatePasswordStrength` in `internal/services/password_policy.go`). Length, the denylist and the context words below carry the strength. The password forms show only the length item.
- Denylist: a password on the embedded list is refused with `password too common`. The list (`internal/services/common_passwords.txt`, loaded by `internal/services/common_passwords.go`) holds 3158 entries and is compiled into the binary; it is offline by design, so no password leaves the instance for a breach lookup. Source: 3100 entries are the most frequent ones of the `ignis-100K` password list of the [Pwdb-Public](https://github.com/ignis-sec/Pwdb-Public) project (Ata Hakçıl, MIT licence, see `THIRD_PARTY_LICENSES.md`), filtered to entries of at least 8 characters (the policy minimum, so a shorter entry could never match), ASCII only, lower-cased and de-duplicated, keeping the first 3100 by frequency; the other 58 are curated by this project (keyboard patterns and words with a year or digit suffix, the product's own among them) and follow them in the file. Matching is case-insensitive and ignores padding for the comparison only: `Password`, `PASSWORD` and ` password ` are one entry.
- Context words: a password that contains, case-insensitively, a word specific to the account or the instance is refused with the same `password too common` message, which names both causes. The words are the product name `ovumcy`; the account email's local part (whole, and each run of letters and digits in it) and its domain labels except the last (the public suffix); and the host of `PUBLIC_BASE_URL` (whole, and its labels except the last). Words shorter than 4 characters are dropped (the product name excepted), because a short word sits inside too many unrelated passwords. The check runs at sign-up, password change, reset and operator reset and owner creation; the reset form's pre-check, which cannot yet name the account, applies the product name and the instance host, and the redeem applies the full rule once the token has resolved the account. The CLI commands that set a password read `PUBLIC_BASE_URL` themselves. While `PUBLIC_BASE_URL` is unset, as it is by default, no host word is checked: the request's `Host` header is the client's to choose, so it is never used in its place.
- Whitespace: a password is stored and compared exactly as typed, leading and trailing spaces included; they count toward the maximum but cannot make up the minimum, so `123456` between two spaces is refused with `weak password`. A password with no visible character is refused with `password too common`. Accounts written while passwords were trimmed hold a hash of the trimmed value, so sign-in, the recovery reset and the settings re-auth checks compare the raw input first and, only when it has edge whitespace, its trimmed form as well. That second comparison doubles the bcrypt work of such a request (one comparison per candidate), and an address with no account spends the same two, so the response does not tell an existing account from a missing one. The attempt budgets are unchanged: one reservation per request, whatever the number of comparisons. A stale-cost rehash is made from the form that matched, so a legacy account keeps its trimmed password.
- A reset that an operator asked for (`ovumcy reset-password`) needs a password other than the one the operator set; that one is refused with `new password must differ`, also with whitespace added at either end, and the reset can be submitted again. If the operator set a password with whitespace at either end, the same one without it counts as another password, and the operator's form keeps signing in beside it: set one without.
- Storage: bcrypt at cost 12 (the `passwordHashCost` constant in `internal/services`, above the library `bcrypt.DefaultCost` of 10) via `golang.org/x/crypto/bcrypt`. Hashes live in `users.password_hash`. bcrypt reads 72 bytes, so a longer password is never handed to it: its HMAC-SHA-256 digest is hashed instead and the stored value starts with a marker (`internal/services/password_hash.go`, formula in [docs/security/cryptography.md](cryptography.md)). Nothing is cut, so passwords that differ only in the last character are different passwords. A password of up to 72 bytes keeps the plain bcrypt form. A successful login whose stored hash predates this floor is opportunistically re-hashed at cost 12 in place (`UpgradePasswordHashCAS`), so the effective cost rises for existing accounts without forcing a reset; this transparent upgrade does **not** bump `auth_session_version` (the credential is unchanged). The write applies only while `password_hash` still holds the hash the login verified, so a password change or reset that lands during the login wins over it.

**Recovery codes:**

- Shape: `OVUM-` plus seven groups of four, 28 characters drawn uniformly via `crypto/rand` from a 32-symbol Crockford-style base32 alphabet (`A`–`Z` without `I`/`O`, digits `2`–`9`) — 140 bits of effective entropy (`GenerateRecoveryCode`, `internal/services/auth_reset_policy.go`). A three-group code (60 bits) issued by an earlier release keeps working until it is used or regenerated; no other length is accepted.
- Storage: bcrypt-hashed in `users.recovery_code_hash`. The plaintext is shown to the user exactly once at issuance and is never retrievable server-side afterwards.
- Online guessing is bounded by the per-account rate limiter (`Rate Limits`, below); the code's entropy (140 bits; 60 for a three-group code still in use) and the bcrypt cost bound offline guessing if the database leaks. Recovery-code hashing involves no `SECRET_KEY` — `GenerateRecoveryCodeHash` is plain bcrypt and verification is a direct compare against `users.recovery_code_hash` — so a database leak **on its own** already permits offline candidate testing; treat any database compromise as a reason to regenerate outstanding recovery codes.

**Session tokens:**

- `ovumcy_auth` payload is sealed (AES-256-GCM under an HKDF-derived key, see *Cookies* in [docs/security/cryptography.md](cryptography.md#cookies)) and verified per request against `users.auth_session_version`.
- Issued by `setAuthCookie`; reissued inline on the originating device whenever `auth_session_version` is bumped (see *Session Invalidation on Credential Rotation* in [docs/security/oidc-and-sessions.md](oidc-and-sessions.md#session-invalidation-on-credential-rotation)).

**TOTP 2FA:**

- RFC 6238 with a 30-second step. A code is accepted for the current step and the one before it; `TOTP_ACCEPT_NEXT_CODE=true` also accepts the next one.
- `REQUIRE_TOTP=true` (off by default) holds a signed-in account without two-factor sign-in at its setup page.
- Secrets are AES-256-GCM encrypted at rest with per-row AAD binding (see *Field-Level Encryption* in [docs/security/cryptography.md](cryptography.md#field-level-encryption)).
- Replay protection: `users.totp_last_used_step` carries the RFC 6238 step index of the last successfully consumed code. `ClaimTOTPStep` performs an atomic `UPDATE … WHERE totp_last_used_step < ?`,
  so the same code cannot be consumed twice and concurrent submissions of the same step collapse to a single winner. The code that confirms an enrollment counts as consumed too: the write that
  enables 2FA stores the step it matched as `totp_last_used_step`, so that code cannot also pass the first sign-in challenge. An enable call that carries no verified step
  is refused before anything is written. Disabling 2FA resets the column to 0 together with the secret.

## Sign-in Paths

Every way to get a session, with the checks each one makes. A test compares the routes below with the
running code, so a new way to get a session has to be added here first.

By default an account is opened by one factor. Once its owner turns two-factor sign-in on, every path
asks for a second one, and none is weaker than the others.

| Path | First factor | With two-factor sign-in on | Failed attempts |
| --- | --- | --- | --- |
| Password: `POST /api/v1/sessions` | Email and password | No session yet: the second step below | Login budget |
| Single sign-on: `POST /auth/oidc/callback` (`GET /auth/oidc/callback` with `OIDC_RESPONSE_MODE=query`) | An identity at the configured provider that is linked to the account. It counts as one factor, whatever the provider asked for | No session yet: the second step below | Per-address OIDC limit; the provider protects its own password |
| Second step: `POST /api/v1/sessions/2fa-challenge` | The sealed cookie the first step issued, valid for 5 minutes | An authenticator code | TOTP login-challenge budget |
| Reset with the recovery code: `POST /api/v1/password-resets/redeem` | Email, current password and recovery code, all checked before the reset cookie is issued | The same: the recovery code stands in for the authenticator code | Recovery budget |
| Reset forced by the operator: `POST /api/v1/password-resets/redeem` | Password or single sign-on | An authenticator code or the unused recovery code, before the reset cookie is issued | Login or OIDC limit, then the TOTP budget |
| First sign-in after sign-up: `GET /register/welcome` | The one-time sealed cookie from the sign-up, valid for 5 minutes | Refused: the owner signs in | One use |

These routes replace the session of a device that is already signed in, after a change that ends
other sessions of the account. Each needs that session and a fresh proof of identity: the current password, a
new sign-in at the provider, or, for `POST /api/v1/users/current/password/step-up`, the second factor.

- `PUT /api/v1/users/current/password`
- `POST /api/v1/users/current/password/step-up`; the new session ends when the replaced one would have
- `POST /api/v1/users/current/recovery-code`
- `PUT /api/v1/users/current/2fa`, `DELETE /api/v1/users/current/2fa`
- `POST /api/v1/users/current/data-wipe`
- `POST /api/v1/users/current/oidc/link/confirm`, `DELETE /api/v1/users/current/oidc/identities/:id`
- `DELETE /api/v1/users/current/sessions`
- `DELETE /api/v1/users/current/sessions/:id`, which ends one other session and leaves the rest
- `GET /auth/oidc/callback/continue`, which finishes a new sign-in at the provider

Nothing else opens an account. The operator's commands set or clear credentials but never open a session.
The calendar-feed address shows that feed alone.

## Rate Limits

Per-IP HTTP rate limits enforced by Fiber's limiter middleware. Defaults are tunable through environment variables:

| Endpoint | Default budget | Env override |
| --- | --- | --- |
| `POST /api/v1/sessions` | 8 requests / 15 minutes | `RATE_LIMIT_LOGIN_MAX`, `RATE_LIMIT_LOGIN_WINDOW` |
| `POST /api/v1/users` | 8 requests / 15 minutes | `RATE_LIMIT_REGISTER_MAX`, `RATE_LIMIT_REGISTER_WINDOW` |
| `POST /api/v1/password-resets` | 8 requests / 1 hour | `RATE_LIMIT_FORGOT_PASSWORD_MAX`, `RATE_LIMIT_FORGOT_PASSWORD_WINDOW` |
| `POST /api/v1/sessions/2fa-challenge` | 8 requests / 15 minutes | `RATE_LIMIT_TOTP_CHALLENGE_MAX`, `RATE_LIMIT_TOTP_CHALLENGE_WINDOW` |
| `POST /api/v1/password-resets/redeem` | 8 requests / 15 minutes | `RATE_LIMIT_PASSWORD_RESET_REDEEM_MAX`, `RATE_LIMIT_PASSWORD_RESET_REDEEM_WINDOW` |
| `/auth/oidc/*` (OIDC sign-in) | 8 requests / 15 minutes | shares `RATE_LIMIT_LOGIN_MAX`, `RATE_LIMIT_LOGIN_WINDOW` |
| `DELETE /api/v1/sessions/current` | 60 requests / 15 minutes | `RATE_LIMIT_LOGOUT_MAX`, `RATE_LIMIT_LOGOUT_WINDOW` |
| `POST /lang` (language switch) | 300 requests / 1 minute | shares `RATE_LIMIT_API_MAX`, `RATE_LIMIT_API_WINDOW` |
| `/api/*` (catch-all) | 300 requests / 1 minute | `RATE_LIMIT_API_MAX`, `RATE_LIMIT_API_WINDOW` |
| `GET/HEAD /healthz`, `GET/HEAD /readyz` (each its own budget) | 300 requests / 1 minute | shares `RATE_LIMIT_API_MAX`, `RATE_LIMIT_API_WINDOW` |
| `GET/HEAD /calendar/feed/:token.ics` | 20 requests / 1 minute | `RATE_LIMIT_CALENDAR_FEED_MAX`, `RATE_LIMIT_CALENDAR_FEED_WINDOW` |
| `GET/HEAD /calendar` | 300 requests / 1 minute | `RATE_LIMIT_CALENDAR_MAX`, `RATE_LIMIT_CALENDAR_WINDOW` |

Every setting above has a ceiling as well as a floor (`cmd/ovumcy/config.go`): a `*_MAX` may not
exceed 100 on the five credential endpoints (login and register each cost a bcrypt compare or
hash; the 2FA challenge and the password-reset redeem cost none, or one only after their token
check accepts — see below), 600
on the per-IP logout row, 200 on the per-account logout budget, 3000 on the API catch-all, 3000
on the calendar page and 120 on the calendar feed, and a `*_WINDOW` must lie between one second
and one day. A value
outside its range is logged at boot and replaced by the default, so a misread unit or a stray
zero cannot widen a budget past its ceiling, let alone switch a limiter off. On the five
credential endpoints the window floor is one minute instead, and a refused `*_WINDOW` (below it,
above a day, unparseable) is logged at boot and BOTH halves fall back to their defaults, as for a
pair above the rate below. On those
five endpoints the pair is also held to a rate: at most 30 requests per minute, checked in
integers as `MAX × 1 minute ≤ 30 × WINDOW`, so `100` over `200s` is the widest a count of 100 may
run and a shorter window no longer widens the budget. A pair above that rate is logged at boot and
BOTH halves fall back to their defaults. On login, register and forgot-password the ceilings bound
the *rate* of bcrypt work an address can demand — at most about half a compare a second; the
bcrypt cost itself (12) is the load-bearing limit and is not lowered to compensate. The 2FA
challenge and the password-reset redeem carry the same ceiling as defence-in-depth against
credential guessing (TOTP codes; reset tokens) even though neither pays that CPU cost on every
request.

The OIDC row separates what the owner does from what another page can make the owner's browser do, because both arrive from the owner's address. An embed, a background fetch, a prefetch or a WebSocket handshake of an `/auth/oidc/*` route is sent to `/login` before anything counts it: it starts no flow and writes no cookie. A start that is not a click on the app's own page (a link from elsewhere, a bookmark) is answered the same way. The owner's own starts and the provider's return draw on the budget. A sign-out that goes on to the provider (`/auth/oidc/logout` and `/auth/oidc/logout/redirect`) does not: it is let through on the sealed cookie the sign-out set in this browser, valid for one minute, and the per-account sign-out budget has counted that sign-out already. Without that cookie the two routes draw on the budget like any other.

A single-endpoint row above is matched the way the router matches, not by raw path bytes: routing is case-insensitive and ignores trailing slashes, so `POST /LANG` and `POST /lang/` reach the same handler as `POST /lang` and draw on the same budget. The match stays exact rather than prefix-wide — `POST /api/v1/sessions/2fa-challenge` does not spend the sign-in row's budget; it draws on its own row above (WEB-70) and on its own per-account TOTP budget below; it checks a TOTP code and pays no bcrypt, except on a challenge before a forced reset (reached by password or through SSO), where a recovery-shaped code is compared against the stored recovery-code hash after the per-account TOTP budget has booked the attempt. `POST /api/v1/password-resets/redeem` likewise draws on its own row above rather than the `/api` catch-all — it first runs `ResolveUserByResetToken` (an HMAC JWT parse plus fingerprint and session-version checks) and only a request carrying a valid token reaches `ResetPasswordAndRotateRecoveryCodeCAS`, where the new password is hashed; a request with no valid token pays no bcrypt at all. The redeem route has no service-level attempt budget behind it, so the edge ceiling is the only bound on guessing reset tokens against it.

A HEAD request to the feed both counts against this budget and is answered by the feed: `RegisterRoutes` gives every GET route a HEAD route with the same handler chain, registered ahead of the terminal `NotFound` catch-all, so HEAD reaches `ServeCalendarFeed` and returns its status and headers with the body dropped on the wire. It used to reach the catch-all's 404 instead — fiber appends a GET route's auto-generated HEAD copy only at startup, behind every directly-registered `Use` middleware — which is why the row above once distinguished "rate-limited" from "answers the feed". A calendar client that probes with HEAD before fetching therefore spends two of the twenty, one per request.

Every one of them refuses in the application's own error format. A client that asked for JSON receives the shared envelope — `error` with the endpoint's stable key (`too_many_login_attempts` and its siblings), `error_detail` with the category and target — plus `retry_after_seconds`, an extension member echoing the `Retry-After` header, so it inherits that header's bound of whole seconds no larger than the configured window. A browser is answered as the flow needs: the auth and settings forms redirect back to the form with a flash, and the language switch — the only public form with no HTMX behind it — renders the localized status fragment, because a full-page navigation cannot display a JSON body. The `.ics` feed has no page, so it answers the envelope.

The calendar feed deliberately does **not** share the `/api/*` budget. When the budget was introduced it was the only unauthenticated endpoint paying a bcrypt compare on every well-formed request — the verifier check on a selector hit, or the timing-equalization dummy on a selector miss — so at the `/api` budget a single IP could spend 300 bcrypts per minute without any credential. Migration 032 moved verification to a keyed MAC (microseconds), which removed that CPU cliff for every row minted since; a row minted before it still pays one bcrypt until its first successful poll writes its MAC in.

Keep the separate budget and keep it small anyway. It bounds the residual bcrypt of not-yet-migrated rows, and it is the only limit on a cookieless surface that needs no credential to reach: a calendar client polls once per refresh interval (typically 15–60 minutes), so 20/minute is already generous for several devices behind one address. Widening it toward the `/api` budget would buy nothing for real clients.

Behind a trusted proxy (`TRUST_PROXY_ENABLED=true`), the per-IP key is the **rightmost untrusted `X-Forwarded-For` hop** relative to `TRUSTED_PROXIES` (`cmd/ovumcy/ratelimit.go` `rateLimitKeyGenerator`), not fiber's default `c.IP()`, which can return a client-supplied entry (mechanism: [`SECURITY_INVARIANTS.md`](../SECURITY_INVARIANTS.md)), so a client-spoofed XFF prefix cannot rotate the key and defeat the limit. With another `PROXY_HEADER` the key is the address in that header. An IPv6 client is counted by its /64.

Plus per-account, identity-keyed budgets enforced by `AuthAttemptPolicy` (`internal/services/auth_attempt_policy.go`). Each budget admits and counts in one step: an attempt is reserved under both buckets before the password or code is compared, the reservation stays booked when the check fails, and a correct credential gives it back. The limit therefore bounds the checks that run (on sign-in and the reset start: per client once the account bucket is spent, see below), however many requests for one account arrive at once, for as long as the key's entry is tracked — the size cap that keeps the map bounded can evict an entry that is still short of its limit under a flood of more than 1024 distinct fresh keys in one scope (an entry at its limit is pinned). A storage or lookup error before a compare keeps its reservation, like a wrong credential: the budget fails closed. The one exception is the 2FA step claim failing after the code already matched, which gives the slot back, since the code was right and the fault tells a guesser nothing. At the ordinary sign-in challenge a 2FA code that is not six digits is refused before the budget is consulted, since no compare happens for it; the checks that also take a recovery code count one like any other attempt:

- Recovery-code redemption (`POST /api/v1/password-resets`): 8 failures / 1 hour, tuned by the same `RATE_LIMIT_FORGOT_PASSWORD_MAX` / `RATE_LIMIT_FORGOT_PASSWORD_WINDOW` pair as that endpoint's per-IP row above, so the two budgets never drift apart. Wired as the `recovery` scope in `internal/services/password_reset_service.go`. A code that is merely malformed spends the budget exactly as a wrong-but-well-formed one does, so failing the format check early is not a free retry; only a submission with no email at all falls back to the client-keyed bucket alone, there being no identity to key on.
- Login attempts: 8 failures / 15 minutes, a default tuned by the same `RATE_LIMIT_LOGIN_MAX` / `RATE_LIMIT_LOGIN_WINDOW` pair as the per-IP row (the wider figures below are multiples of it), keyed on the plain login route (`POST /api/v1/sessions`). Before the compare only the client gates refuse — the per-address bucket and, for an IPv6 client, its /64 (8), /56 (16) and /48 (32) — together with an account ceiling of 64 failures from all clients, which refuses the correct password too until the window ages out. Below the ceiling, once the per-account bucket is spent, the correct password still signs in (to the 2FA step where enrolled) and anything else answers `too_many_login_attempts`, so knowing an email cannot keep its owner out. The password-reset start applies the same rule to its two factors. The trade is stated in [*Known Information Disclosure*](known-disclosures.md). WEB-77 removed the only other route that used to check a submitted password against this same budget, the `/auth/oidc/link-confirm` handler (retained-but-unreachable since #701, deleted for good in WEB-77); see *Where a link is actually created* in [docs/security/oidc-and-sessions.md](oidc-and-sessions.md).
- Logout attempts: 20 per 15 minutes, keyed on the **owner** of the session being ended
  (`LogoutAttemptIdentity`). It deliberately does not name the session: `RevokeAuthSessions` bumps
  `AuthSessionVersion`, so the token is refused on the next request and no session reaches this
  route twice — a session-keyed budget would record one attempt per key, never trip, and leave the
  browser sign-out route (`POST /logout`, which the per-IP row above does not cover) with no
  account-side cap at all. Its client bucket is `(address, account)` like the re-authentication
  budget's, never the address by itself: that is the per-IP row's job, and a plain address bucket
  at this size ran a second, tighter per-address cap under it (a household behind one address, or a
  test run from one, was refused its 21st sign-out while each owner still had budget). Unlike the
  rows around it this one counts **every** logout,
  not only failures, so an owner's 21st sign-out inside the window is refused too. The
  check runs **after** `RevokeAuthSessions` and after the session cookies are cleared
  (`internal/api/handlers_auth_session_login.go`): a spent per-account budget never keeps a session alive on a
  device the owner is leaving; what the `429` withholds is the provider sign-out bridge and the
  success answer. A logout is an attempt against this budget only — it lives in its own limiter
  under its own scope and never adds a failure to, or resets, the login, recovery or TOTP budgets.
  Tuned by `RATE_LIMIT_LOGOUT_ACCOUNT_MAX` / `RATE_LIMIT_LOGOUT_ACCOUNT_WINDOW` — deliberately its
  own pair, not the `RATE_LIMIT_LOGOUT_*` per-IP row above: the per-IP budget must stay wide enough
  for several owners behind one address, which is exactly why it cannot double as the account budget.
  That per-IP row is edge middleware and refuses before the handler, so it counts only answers
  below 400: an unauthenticated or token-less `DELETE` from a shared address is refused without
  spending it. It is counted while it is in flight, though, and a request the row answers `429`
  itself keeps its count, so concurrent refused requests can keep the row exhausted until the
  window ends.
- TOTP login challenge: 5 failures / 15 minutes, counted for the client and also for the account, over all
  clients together. What that leaves to guessing: a code has six digits, and at most two of the million
  possible ones are valid at a time (the current 30-second step and the one before it). Someone who already has the password gets 480
  guesses a day, so guessing without a pause succeeds with a chance of about 0.1 % in a day, 3 % in 30 days
  and 30 % in a year. With `TOTP_ACCEPT_NEXT_CODE=true` three codes are valid, and the year comes to about
  41 %. Restarting the server empties the count. Each wrong code leaves an `auth.2fa` line with
  `outcome="denied"` in the log, and changing the password ends the guessing.
- TOTP disable: 5 failures / 15 minutes, and not a budget of its own: the password check of
  `DELETE /api/v1/users/current/2fa` draws the settings re-authentication budget below, so a wrong
  password there and a wrong password on any settings action spend one per-account count. Once it
  is spent the endpoint answers `429` even for the correct password. The disable also needs a
  second factor in `code`, checked only after the password verified: a current authenticator code
  or the account's recovery code. That code draws the TOTP login-challenge budget above: its
  per-account bucket is shared with sign-in, so wrong codes at sign-in and at disable spend one
  count, while its per-client bucket is keyed on `(client, account)` like the settings
  re-authentication budget, so one owner's wrong codes do not lock another account on the same
  address. A blank or malformed code is not counted. Once that budget is spent the endpoint
  answers `429` even for the correct code. A recovery code is spent by the disable, in the same
  write; an authenticator code is claimed like a sign-in code and cannot be replayed. On an
  account without 2FA there is no second factor to check, and the disable changes nothing. With
  2FA on, regenerating the recovery code (`POST /api/v1/users/current/recovery-code`) takes the
  same second factor on the same budget, and a new enrollment never replaces an enrolled secret:
  otherwise the password alone could mint a recovery code, or swap the authenticator, and so
  strip the factor. An owner who has lost the authenticator and has no unused recovery code
  cannot turn 2FA off themselves: the operator's `reset-password --full` is the way back. With
  2FA on, enrolling a local password through the OIDC step-up
  (`POST /api/v1/users/current/password/step-up`) takes the same second factor on the same
  budget, before the provider hop, since the enrollment mints a recovery code.
- TOTP enrollment code: 5 failures / 15 minutes, counting each wrong code submitted to
  `PUT /api/v1/users/current/2fa` (the TOTP-enrollment confirmation). A code from a setup page
  that a later visit replaced is refused `409` unchecked and not counted. That request's password
  draws the settings re-authentication budget below, which books only a wrong password. Once this
  budget is spent the endpoint answers `429` before the code is checked, even for the correct code,
  and only an enrollment that commits clears it. A missing or wrong-length code is refused without
  being counted. Keyed like the settings re-authentication budget, on `(client, account)` and on
  the account alone.
- Settings re-authentication: 5 failures / 15 minutes, one budget per account covering every password-gated settings action — `POST /api/v1/users/current/data-wipe/validate`, `POST …/data-wipe`, `DELETE /api/v1/users/current`, `PUT …/password`, `PUT …/2fa` (the TOTP-enrollment confirmation), `DELETE …/2fa` (the TOTP disable above), `POST …/recovery-code` (recovery-code regeneration), `POST …/oidc/link/step-up`, `DELETE …/oidc/identities/{id}`, and `DELETE …/sessions/{id}` and `DELETE …/sessions` (signing other devices out). A failure on any of them spends the same count, so a signed-in session gets no more password guesses in a window than the sign-in form allows, whichever endpoints it spreads them over; the login budget stays separate. Without it these would be faster password oracles than the login form (the `/api` catch-all allows 300 requests per minute against login's 8 per 15 minutes), and `/data-wipe/validate` changes no state, which makes it a pure oracle. Once the budget is spent the endpoints answer `429` even for the correct password. The budget is keyed on `(client, account)` and on the account alone, deliberately **not** on the client address by itself: several independent owners share one address on a household instance, and one owner mistyping must not lock out the others, while the account-wide bucket still caps an attacker rotating addresses.

Sending a webhook test message from settings has its own cap, 5 sends per hour for each account, not configurable.

Per-account budgets are keyed by `HMAC-SHA256(SECRET_KEY, "ovumcy.auth-attempt.identity.v1:" || identity)`, so the limiter never persists the raw identifier.

The login, recovery, TOTP and re-authentication budgets share one in-memory `AttemptLimiter`
(`internal/services/attempt_limiter.go`; the logout budget runs on a limiter of its own), whose
keys are partly attacker-chosen — the login form accepts any email — so it bounds its own memory:
a sweep drops entries whose window has lapsed and trims a scope holding more than 1024 live entries
back to that many, coldest first. It runs every 128 booked attempts, and sooner when new keys would
take a scope past 1152. Neither bound can lift a budget that is still live.
Every entry carries the scope, limit and window it was recorded under, so the sweep judges each
entry by its own window (a login failure's sweep does not erase a recovery entry forty minutes
early), the cap counts one scope at a time (a flood of login identities never reaches a TOTP or
recovery entry), and an entry at its limit — an active lockout — is pinned until it expires. What
bounds the pinned population is the attacker's own spend: each lockout costs `limit` refused
requests inside one window, which the per-IP rows above already meter.

# GDPR Operator Guide

Ovumcy is privacy-critical software that handles sensitive health data (menstrual and reproductive cycle records). This guide is for whoever runs an instance: it maps each EU/UK GDPR obligation onto the technical controls the software provides and onto the operator actions the code cannot perform for you.

This document is operator guidance, not legal advice. If you self-host Ovumcy for users other than yourself, consult a qualified privacy professional in your jurisdiction.

## Who Is Responsible for the Data

- **The Ovumcy project receives no data from any instance.** The server connects only to destinations its operator configured or an owner saved (database, identity provider, webhook); it sends nothing to the project — no telemetry, error reports, update checks or analytics. The full list, and the test that guards where outbound clients are built, is in [`SECURITY.md → Outbound connections`](../SECURITY.md#outbound-connections).
- **Whoever runs an instance for other people is the data controller** for the personal data it processes: they decide why and how it is hosted. That includes any organisation, and a person hosting for others outside the household exemption below.
- **Purely personal use** — one person running an instance for their own records — falls under the household exemption of GDPR Art. 2(2)(c). Hosting for a partner or family: see [the next section](#hosting-for-a-partner-or-family). The controls below are worth having either way, because the data is the same.
- **`ovumcy.cloud`** is a separate service for the Ovumcy mobile app. It does not host this web tracker, a self-hosted instance sends it nothing, and this guide does not cover it.
- **Hosting providers.** Running Ovumcy on a server someone else administers puts that provider in reach of the data; see [Data Processing Agreement](#data-processing-agreement) below and [Third-Party and Managed Hosting](self-hosted.md#third-party-and-managed-hosting).

### Hosting for a partner or family

This section is the project's reading of the public texts, not legal advice. No court has ruled on an instance shared within a family, so it is an interpretation.

The sources:

- [GDPR Art. 2(2)(c) and Recital 18](https://eur-lex.europa.eu/eli/reg/2016/679/oj): the Regulation does not apply to processing by a natural person in the course of a purely personal or household activity, with no connection to a professional or commercial activity. It still applies to whoever provides the means for that processing.
- [CJEU C-101/01 *Lindqvist*](https://eur-lex.europa.eu/legal-content/EN/TXT/?uri=CELEX:62001CJ0101), para. 47: the exemption covers only activities in the course of private or family life, not data made accessible to an indefinite number of people.
- [CJEU C-212/13 *Ryneš*](https://eur-lex.europa.eu/legal-content/EN/TXT/?uri=CELEX:62013CJ0212), paras. 29–33: the exemption is construed narrowly. It covers only activity that is *purely* personal or household, not activity directed outwards from the private setting.
- [CJEU C-25/17 *Jehovan todistajat*](https://eur-lex.europa.eu/legal-content/EN/TXT/?uri=CELEX:62017CJ0025), para. 42: the same two limits, an unrestricted audience and reaching beyond the private setting.

These rulings were given under Directive 95/46, whose household exemption has the same wording as GDPR Art. 2(2)(c).

Drawn from those sources, a family instance is most likely within the exemption when all of these hold:

1. No fee is charged, and the instance has no work or business purpose.
2. Accounts belong only to a narrow circle of people the host knows personally.
3. Sign-up is closed (`REGISTRATION_MODE=closed`, or the default `first-owner` once the first account exists), so nobody outside that circle can create an account.

The project also recommends a fourth condition. The sources do not state it as a requirement.

4. The host does not use their server or database access to read other members' records.

The exemption does not apply when an instance has open sign-up, accounts for friends of friends or colleagues, or paid access. In those cases the person running it is the controller of special-category health data, with the Art. 9 duties that follow: an explicit lawful basis (see [Lawful Basis](#lawful-basis-art-6--art-9) below), the data-subject rights, and the security and breach obligations this guide describes.

## What the Software Helps an Operator Meet

Ovumcy helps an operator meet these obligations; it does not meet them on the operator's behalf, and running it does not by itself make a deployment lawful.

| Obligation | What the software does | Backed by |
| --- | --- | --- |
| Portability (Art. 20) | CSV and JSON export of the day-level health record; the JSON export restores into another instance | [`docs/export.md`](export.md); tests listed in [`SECURITY.md`](../SECURITY.md#test-enforcement-matrix) (Art. 20 row) |
| Erasure (Art. 17) | `Clear data` removes the health record and keeps the account; `Delete account` removes the account and every user-scoped row. Both work with the limits described under [Backup Restore and Erasure](#backup-restore-and-erasure): a backup taken before the request still holds the data, and a restore brings it back | [`Retention and Deletion`](security/data-handling.md#retention-and-deletion); tests listed in [`SECURITY.md`](../SECURITY.md#test-enforcement-matrix) (Art. 17 row) |
| Data minimisation (Art. 5(1)(c)) | Stores only what the Data Inventory lists, and no analytics or third-party identifiers | [Data Inventory](#data-inventory) |
| No third-party tracking | No analytics, ad trackers, telemetry or third-party identifiers; the browser loads nothing from another origin | [`SECURITY.md → Outbound connections`](../SECURITY.md#outbound-connections); [Cookie Consent](#cookie-consent-eprivacy) |

## Scope

| You are | This guide |
| --- | --- |
| Self-hosting for yourself only | Purely personal use falls under the household exemption (see above). The relevant work is still encryption at rest, backup hygiene, and `SECRET_KEY` management. |
| Self-hosting for a household / partner | Where the household exemption does not apply ([conditions](#hosting-for-a-partner-or-family)), add a written agreement covering consent and breach notification expectations. Encryption-at-rest and access control sections are mandatory. |
| Self-hosting for a small group or organisation | All sections apply. You may also need a Data Processing Agreement template, a public privacy notice tailored to your deployment, and a DPIA. |

Ovumcy is single-tenant, single-instance software. Multi-tenant SaaS, organisational identity management, and shared-controller arrangements are explicitly out of scope.

Ovumcy is built for personal and household self-hosting. It is not, by itself, a turnkey GDPR compliance solution for a public multi-user service: consent records (policy version, timestamp, withdrawal), a DPIA, and controller documentation are the operator's responsibility and are not implemented in-app.

## Lawful Basis (Art. 6 + Art. 9)

Ovumcy processes menstrual and reproductive health information. Under Art. 9(1) GDPR this is a **special category** of personal data and requires a specific Art. 9(2) lawful basis on top of Art. 6.

| Operator deployment | Likely Art. 6 basis | Likely Art. 9 basis |
| --- | --- | --- |
| Household / partner, where the household exemption does not apply | Art. 6(1)(a) consent | Art. 9(2)(a) explicit consent — captured in writing |
| Small group | Art. 6(1)(a) or (b) | Art. 9(2)(a) — explicit, granular, revocable, capturable |

The `/privacy` page renders a public-facing privacy notice that states what is stored and that data leaves the server only through integrations the owner enables; the canonical egress statement — the authoritative enumeration of the paths data can leave by, the owner-armed `.ics` calendar feed among the surfaces it governs — is the Data Inventory preamble of [`docs/security/data-handling.md`](security/data-handling.md#data-inventory). Operators running Ovumcy for anyone other than themselves should layer a deployment-specific privacy notice on top — naming the controller, lawful basis, and Data Subject contact route.

## Data Inventory

The full data inventory lives in [`docs/security/data-handling.md`](security/data-handling.md#data-inventory) under "Data Inventory". The short version:

- `users`: identity, password/recovery hashes, cycle preferences, tracking flags, interface language, last observed time zone, optional encrypted TOTP secret, the owner's reminder webhook URL (stored encrypted), and — once the owner generates a calendar feed — its token columns and the day it was last polled.
- `daily_logs`: per-day cycle entries, owner-controlled symptoms, free-text notes.
- `symptom_types`: owner-managed symptom catalogue.
- `cycle_day_reminders`: the owner's cycle-day webhook reminder rules (cycle day, hour, last-sent day) and an owner-entered free-text label per rule — for example a medication name — which leaves the server only when the owner opts that rule in.
- `oidc_identities`: federated-login link (only when OIDC is enabled).
- `auth_sessions`: one row per signed-in device — when it signed in, when it was last active, whether it was remembered or signed out — keyed by a hash of the session id. No IP address, user agent or device name. Each row is kept for 30 days after its session's lifetime ends and is deleted at the next sign-in on the instance after that.
- Auxiliary short-lived tables: `register_pickup_tokens` carries a required `user_id`; `oidc_logout_states` (whose stored provider-logout `id_token_hint` is sealed at rest) carries a `user_id` since migration 031, migration 033 purged the NULL rows written before it, and `Save` refuses an unattributed write — so every row is owner-attributed and the explicit per-user delete covers the whole table at the moment erasure is requested. Neither foreign-keys to `users`; every row is TTL-bounded regardless.
- `app_state`: non-personal operational key-value bookkeeping (for example, the built-in reminder scheduler's last-run marker) — not scoped to any user.
- `operator_actions`: the operator journal — one row per state-changing command-line action (command name, outcome, time, the option names used, and the id of the account it addressed). It holds no email address, password, token, URL or free text, is deleted 400 days after the action, and has its account id cleared when that account is erased, so it never names an erased owner.

**No personal data beyond the above is stored.** No analytics, telemetry, third-party identifiers, advertising attribution, error reports, or per-web-request audit log (the operator journal above records command-line actions only; its one personal datum is the account id, cleared when that account is erased). Per-action security-event logging is **off by default** and can be enabled per deployment through `AUDIT_LOG_ENABLED=true`; without it, a short line for a fixed list of account actions names no account.

## Data Subject Rights (Art. 15-22)

| Right | How Ovumcy supports it | Operator action |
| --- | --- | --- |
| **Access (Art. 15)** | The data subject can view all their records in the dashboard, calendar, and stats pages, and their account profile and cycle/tracking settings in `Settings`. The machine-readable exports (`GET /api/v1/exports/csv`, `GET /api/v1/exports/json`, and the opt-in cycle summaries `GET /api/v1/exports/cycles`) cover the **day-level health record**: per-day entries, notes, and custom symptoms as logged on an exported day. The JSON export also lists every custom symptom of the account with its icon, colour and hidden state, never logged ones included. They do **not** include the account profile (email, display name), cycle/tracking settings (the one exception: the JSON export carries the onboarding `last_period_start`, see [export.md](export.md)), or reminder/webhook configuration including the cycle-day reminder rules and their labels — those remain viewable in the UI. | None required when the subject controls their own login and can read both the export and their `Settings`. For a third-party subject, fulfil within one month by exporting the health record on their behalf **and** separately supplying the profile and settings fields (from `Settings`; `ovumcy users list` prints only the id, email, role, display name, onboarding state and creation time). |
| **Rectification (Art. 16)** | Every cycle, day and symptom field is editable from the UI, and so are the display name and the cycle/tracking/reminder/interface settings; the email address is read-only after registration and has no in-app rectification control. Note that hiding a custom symptom in `Settings → Symptoms` (the UI "delete", `DELETE /api/v1/symptoms/{id}`) is an **archive**, not an erasure: the symptom stays restorable and its name persists in the database until `Clear data` or account deletion removes it. | None for in-app fields. An email-rectification request is an operator action: `ovumcy users set-email --id <id> <email>` (see [README → Operator CLI](../README.md)), which also revokes the account's sessions; there is no UI control for it. |
| **Erasure (Art. 17)** | `Settings → Clear data` (`POST /api/v1/users/current/data-wipe`) wipes per-account health records while keeping the account active. `Settings → Delete account` (`DELETE /api/v1/users/current`) removes the account entirely, including built-in and custom symptoms. Every user-scoped row — `daily_logs`, `symptom_types`, `cycle_day_reminders`, `oidc_identities`, `register_pickup_tokens`, `oidc_logout_states`, `auth_sessions` — is deleted **explicitly**, not left to `ON DELETE CASCADE`: foreign-key enforcement is a runtime pragma in SQLite, `register_pickup_tokens` carries no foreign key at all, and erasure has to hold on an instance running with `foreign_keys` off. The cascade declared in migration 014 is defence in depth, never the mechanism. Both flows bump `auth_session_version` and require fresh re-authentication: the current local password, or — for an account provisioned through OIDC, which has no password to confirm with — a fresh purpose-bound step-up at the identity provider. Neither flow is unavailable to a subject for want of a local password. See [`Retention and Deletion`](security/data-handling.md#retention-and-deletion). | Document the contact channel for subjects who cannot self-serve, and erase on their behalf with `ovumcy users delete`. On an instance that has never started with a writable calendar-feed restore fence configured, that command refuses instead of deleting anything — see [self-hosted.md → Calendar Feed Restore Fence](self-hosted.md#calendar-feed-restore-fence). Schedule a backup purge that respects the deletion (see *Backups*, below). |
| **Restriction (Art. 18)** | Built-in tracking toggles let owners hide sex activity, cycle factors, and notes from new entries. Stored history stays in the database; if a subject demands full processing pause, use `clear-data` or revoke their account credentials. | Manual operator action if a subject requests full restriction beyond UI hiding. |
| **Portability (Art. 20)** | CSV and JSON exports provide the day-level health record (per-day entries, notes, and symptoms logged on those days) in machine-readable form, and the JSON export the account's whole list of custom symptoms. Account profile and cycle/tracking settings are not part of the export (except the JSON export's `last_period_start`); they are viewable and rectifiable in `Settings`. | None required for the health record. If a portability request also covers profile/settings, supply those separately, from `Settings`. |
| **Objection (Art. 21)** | Ovumcy does not process data for direct marketing or automated profiling. There are no objection cases that apply technically. | None required. |
| **Automated decision-making (Art. 22)** | Ovumcy's cycle predictions are statistical aggregations of the owner's own logs. They are not used to make decisions producing legal effects on the subject. | Document this clearly in your deployment-specific privacy notice if you carry one. |

## Lawfulness Checks Ovumcy Already Enforces

| Control | File | Test |
| --- | --- | --- |
| Owner-only middleware on every signed-in state-mutating `/api/*` endpoint | [`internal/api/routes.go`](../internal/api/routes.go) | [`internal/api/owner_only_coverage_regression_test.go`](../internal/api/owner_only_coverage_regression_test.go) |
| Sealed (AEAD) auth, recovery, reset, OIDC, TOTP, flash and calendar-feed-reveal cookies (every purpose, listed in [cryptography.md → Cookies](security/cryptography.md#cookies)) | [`internal/api/secure_cookie_codec.go`](../internal/api/secure_cookie_codec.go) | `internal/api/secure_cookie_codec_*_test.go` |
| CSRF protection on every state-changing request except the OIDC callback, which its one-time state cookie protects | [`cmd/ovumcy/server.go`](../cmd/ovumcy/server.go) | `internal/api/state_mutation_csrf_regression_test.go` |
| Session revocation on credential rotation | [`internal/services/auth_service.go`](../internal/services/auth_service.go) | `internal/api/auth_password_change_session_regression_test.go` and siblings |
| No email, note text, token or IP in log lines; the always-on operational lines and the opt-in audit stream may name a numeric `user_id` ([Logging Policy](security/logging.md#operational-diagnostics-always-on)) | [`internal/api/request_logging.go`](../internal/api/request_logging.go) | `cmd/ovumcy/main_test.go` (`TestAuthRateLimitHandlerLogsSecurityEventWithoutPII`, `TestCSRFMiddlewareErrorHandlerLogsSecurityEventWithoutPII`) |
| Field encryption at rest (TOTP secret, webhook URL, logout `id_token_hint`) | [`internal/security/field_crypto.go`](../internal/security/field_crypto.go) | [`internal/security/field_crypto_test.go`](../internal/security/field_crypto_test.go) |

The full mapping from `SECURITY.md` claims to enforcing tests lives in [`SECURITY.md → Test Enforcement Matrix`](../SECURITY.md#test-enforcement-matrix).

## Encryption at Rest (Art. 32)

Ovumcy encrypts **a specific subset** of database fields at the application layer (the TOTP secret, the reminder webhook URL and the stored provider-logout `id_token_hint`, via AES-256-GCM with HKDF-derived keys and per-row AAD binding). **It does not encrypt the database file itself.** This is a deliberate scope choice for a single-tenant self-hosted application; for the operator-as-adversary threat model see [`Threat Model`](security/threat-model.md#threat-model).

For GDPR Art. 32 (security of processing), operators must add filesystem- or volume-level encryption appropriate to their environment:

| Platform | Recommended baseline |
| --- | --- |
| Linux server | LUKS-encrypted block device for `/var/lib/ovumcy` (or wherever `data/` lives). |
| Docker / Compose | Mount the SQLite volume on a host directory that lives on an encrypted block device. The compose stack does not perform encryption itself. |
| Postgres advanced path | Enable Postgres TDE (or the equivalent provided by your distribution); separately encrypt the underlying volume. |
| Backups | The SQLite/Postgres archive **must** be encrypted independently of the host disk. Common choice: `age` or `gpg` with a key kept separate from `SECRET_KEY` and from the data backup itself. |

`COOKIE_SECURE=true` and HTTPS at the reverse proxy are **mandatory** for production; they cover Art. 32 in transit. The OIDC handler refuses to issue its sign-in cookies when `COOKIE_SECURE=false` because those cookies require `SameSite=None`, which is invalid over plain HTTP. The misconfiguration is caught earlier than that, though: with `OIDC_ENABLED=true` and `COOKIE_SECURE=false` the app **refuses to start** (`OIDC_ENABLED=true requires COOKIE_SECURE=true`), so an operator learns at boot rather than when the first subject tries to sign in.

## `SECRET_KEY` Management

`SECRET_KEY` (or the file behind `SECRET_KEY_FILE`) is the single application-wide secret. See [`SECRET_KEY Usage Map`](security/cryptography.md#secret_key-usage-map) for the full derivation table.

Operational rules:

1. Generate `SECRET_KEY` with at least 32 bytes of cryptographically secure randomness — `openssl rand -hex 32` or equivalent. Ovumcy refuses placeholder values like `change_me_in_production` at startup.
2. Store the secret separately from the data backup. Restoring data with a different key invalidates auth cookies and breaks 2FA. The backup/restore split is documented in [`docs/self-hosted.md`](self-hosted.md).
3. Rotation impact on TOTP-enabled accounts is documented in [`SECRET_KEY Usage Map`](security/cryptography.md#secret_key-usage-map). Plan rotation as planned maintenance and communicate it in advance.

## Records of Processing (Art. 30)

Per-action audit logs are **off by default** (`AUDIT_LOG_ENABLED=false`). While they are off, a fixed list of account actions (sign-in, recovery, export, erasure and the like) leaves a short line with the action, the outcome and a fixed reason, and no account id, email or address; on an instance with one owner it still tells when that owner did something, so keep the default log accordingly. When you enable them via `AUDIT_LOG_ENABLED=true`, the runtime emits per-action lines to stderr containing the action name, outcome, sanitized request path, response format, and (for authenticated requests) `user_id` and role. Sign-in (its second-factor and provider steps included), sign-up and recovery-start lines carry `account_ref` instead, a keyed hash of the login email: a pseudonym, not anonymous data, and it stays in the logs after the account is deleted. The full schema is documented in [`Logging Policy`](security/logging.md#logging-policy).

Enable them before you need them: the stream starts at the restart that turns it on and cannot cover earlier requests, so an investigation that begins after an incident has no audit lines for it.

If you have a multi-subject deployment and need an Art. 30 record, enable audit logs and route them to a tamper-resistant store (journald with `Storage=persistent`, an external syslog server, or an immutable object store). Treat the resulting log stream as the same sensitivity class as the database itself; rotate and access-control it accordingly.

## Breach Notification (Art. 33)

In the default configuration Ovumcy calls no external service. When the operator enables OIDC, or an owner enables webhook reminders or subscribes to the calendar feed, the identity provider, the webhook endpoint or the calendar service becomes a recipient the operator must account for. A breach in the strict GDPR sense therefore requires the database, `SECRET_KEY`, the host system, or an owner-configured integration endpoint to be compromised.

The disclosure channel for vulnerabilities is [`SECURITY.md → Reporting a Vulnerability`](../SECURITY.md#reporting-a-vulnerability). For a confirmed breach affecting personal data of EU/UK subjects, the controller (you, the operator) must notify the relevant supervisory authority within **72 hours**, unless the breach is unlikely to result in risk to the rights and freedoms of natural persons.

Operator workflow:

1. Detect — enable `AUDIT_LOG_ENABLED=true` **before you need it**, and keep the reverse-proxy access logs: together they are the minimum useful signal source. The audit stream records only from the restart that turns it on, so it cannot show what happened before; which account a line is about, and most refusals of a tampered or revoked session cookie, exist only there. Which lines to pull, and how to keep them: [docs/incident-response.md](incident-response.md).
2. Contain — rotating `SECRET_KEY` (planned maintenance window) is one lever, and it revokes no password, recovery code or linked OIDC identity. All active auth cookies become invalid. Unless the old key is set in `SECRET_KEY_PREVIOUS` while you run `ovumcy reencrypt-fields`, every 2FA-enrolled account is refused at its next sign-in with `two-factor unavailable` (its TOTP secret no longer decrypts; the owner recovers through `/forgot-password` with the password and recovery code, or you run `ovumcy reset-password --full <email>`). Every calendar-feed subscribe URL — of any generation, including pre-migration-032 ones (disarmed at the first boot under the new key) — stops serving. Verify containment: a leaked feed URL must return `404` after the restart. The order of the steps, the per-account and whole-instance levers and the other secrets to rotate are in [docs/incident-response.md](incident-response.md).
3. Notify — file with your supervisory authority within 72 hours.
4. Notify affected subjects when the breach is "likely to result in a high risk".

## DPIA Trigger

A Data Protection Impact Assessment is recommended (and frequently required by national law) when processing involves special-category data on a large scale or systematic monitoring. Even a single household instance benefits from a short DPIA covering: lawful basis, data minimisation justification, retention, encryption-at-rest design, and breach plan. Ovumcy ships the technical inputs you need; the DPIA itself is an operator artefact.

## Retention

Ovumcy does not auto-delete user records. Health data is retained until the data subject (or the operator on their behalf) invokes `clear-data` or `delete-account`. This is consistent with the way the application is used — a multi-cycle longitudinal record is the product.

If your deployment commits to a specific retention period (for example, "delete logs older than 5 years"), know that no supported tooling implements one today: the internal repository methods are not reachable from outside the binary, and no CLI subcommand performs partial or age-based deletion. Selective retention therefore means direct SQL against `daily_logs` with the same per-`user_id` scoping the application uses (against a stopped instance or a verified backup), or a feature request. There is no built-in **retention** scheduler — the built-in reminder scheduler named under *Data Inventory* schedules webhook reminders, never deletion.

Auxiliary short-lived tables (`register_pickup_tokens` ≤ 5 min, `oidc_logout_states` ≤ 7 days — a fixed value Ovumcy sets itself, not supplied by the OIDC provider; `auth_sessions` ≤ the session's own lifetime, 7 days or the remember-me lifetime of 30 days by default and 365 at most, plus 30 days) are TTL-bounded; an expired row is refused, and is removed by a later operation on the same table.

## Backup Restore and the Calendar Feed

Restoring the data volume from a backup returns the database to its state at backup time, including `calendar_feed_selector` and the verifier columns. If an owner revoked or rotated their calendar-feed subscription after that backup was taken, those columns come back exactly as they were, and the old subscribe URL would work again.

Ovumcy answers that itself rather than asking the operator to remember. A **restore fence** keeps a marker outside the database — a file in a location your database backups do not capture, configured with `CALENDAR_FEED_FENCE_PATH` and mounted by the bundled compose stacks — and advances it on every change to the set of armed feeds. A restored database carries an older marker than the file does, and the instance disarms every armed calendar feed on the boot that follows, before it accepts a request. Owners re-generate their subscribe URL from `Settings → Calendar feed`, and a revocation made while a v2.0.0 or later binary ran against the database does not come back. A release older than v2.0.0 has no fence, so a revocation made after a downgrade to one leaves no trace in the file: restoring a backup taken before it and then starting v2.0.0 or later with the same `SECRET_KEY` and fence file brings that feed back. Deleting the fence volume before upgrading again is the only protection, and [docs/upgrade-history.md](upgrade-history.md#downgrading-past-a-migration-older-than-053) gives the steps.

Two consequences worth knowing. A restore disarms every armed feed on the instance, not only the one that was revoked, because the fence records that feed state moved on, not which owner's row moved. And an instance with no fence available at all — no mount, no variable — falls back to disarming every armed feed on every start, and says so in its startup log: without somewhere to keep the marker, a restored backup cannot be told from the database it replaced. The instance itself still starts and serves requests either way; the operator CLI does not. `ovumcy users delete` and a forced `ovumcy reset-password` also revoke a feed, and on such an instance they refuse instead of completing, because each must confirm that same fence and advance it with its own write — see [self-hosted.md → Calendar Feed Restore Fence](self-hosted.md#calendar-feed-restore-fence). Do not include the fence location in your database backups, and do not restore it alongside them: a fence restored together with the database agrees with it, and agreement is what the mechanism reads as "nothing was rolled back".

## Backup Restore and Erasure

Restoring the data volume from a backup returns the database to its state at backup time — including any rows a `clear-data` or account-deletion request removed *after* that backup was taken. Neither operation leaves a tombstone or a log entry inside the database itself that names the erased account, so a restore has no way to tell that an erasure ran and cannot re-apply it. An operator who restores from a pre-erasure backup to recover from an unrelated incident will silently undo a data subject's erasure request along with it, without either party being aware. Keep erasure requests recorded outside the database (a ticket system, an operator log with its own retention) and re-apply any request timestamped after the backup once a restore completes. See [self-hosted.md → Post-Restore Verification](self-hosted.md#post-restore-verification) for the full restore checklist, including the analogous calendar-feed case above.

## Cookie Consent (ePrivacy)

Ovumcy uses only first-party functional cookies (auth, CSRF, language, timezone, flash, OIDC state, recovery, reset). All are strictly necessary for the requested service and therefore do not require an ePrivacy consent banner. The full inventory is in [`Cookies`](security/cryptography.md#cookies). The language cookie is also mirrored on the account (`users.interface_language`) so a signed-in owner keeps their language on a new device; it is a display preference, stored under the same lawful basis as the rest of the account settings.

There are no analytics, advertising, or third-party tracking cookies. The strict Content Security Policy (`default-src 'self'; script-src 'self'; ...`) keeps third-party scripts and loads out of the page, so no third party can set or read a cookie through it; it does not restrict first-party cookies, which are exactly the ones listed above. If you ever add an integration that introduces non-essential cookies, ePrivacy obligations attach and you must add a consent banner.

## Data Processing Agreement

The Ovumcy project is not a processor for a self-hosted instance: it receives none of its data (see [Who Is Responsible for the Data](#who-is-responsible-for-the-data)). If you self-host for other people and your hosting provider has access to the underlying volumes (most managed VPS providers do), you need a DPA with that provider. Ovumcy provides nothing to sign.

## Compliance Sanity Checklist

For an operator running Ovumcy for one or more other people:

- [ ] HTTPS terminated at a reverse proxy.
- [ ] `COOKIE_SECURE=true` and `TRUST_PROXY_ENABLED=true` set in `.env`.
- [ ] `SECRET_KEY` generated with `openssl rand -hex 32` or equivalent.
- [ ] Database file lives on an encrypted volume.
- [ ] Backups encrypted with a key separate from `SECRET_KEY`, stored in a separate location.
- [ ] `AUDIT_LOG_ENABLED=true` and logs shipped to a tamper-resistant store if you carry an Art. 30 obligation.
- [ ] Deployment-specific privacy notice in place naming the controller and the lawful basis.
- [ ] Process documented for handling DSARs (access/erasure) and breach notification.
- [ ] Tested the export, clear-data, and delete-account flows from a real user's perspective.
- [ ] If using OIDC, verified `OIDC_CA_FILE` points to a regular file ≤ 1 MB containing valid PEM (Ovumcy enforces this at startup).

For a single-self deployment, only the first six items are practically meaningful.

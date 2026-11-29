# Data Inventory, Retention & Deletion

_Part of the [Ovumcy security policy](../../SECURITY.md)._

## Data Inventory

What Ovumcy persists per account and per record. All storage is in the operator's configured SQLite file or Postgres database; nothing is sent to any external service unless the owner explicitly enables an integration (OIDC sign-in, or webhook reminders — see [docs/notifications.md](../notifications.md)), and the one **pull-based** egress path — the `.ics` calendar feed, which a calendar client of the owner's choosing polls — is likewise armed only when the owner generates its subscribe URL. Of the three, the webhook and the feed are the two standing paths that carry **health-derived** data to a third party (`SECURITY.md`'s "exactly two"); the OIDC exchange carries identity, never the health record. This paragraph is the canonical egress statement; README defers to it explicitly, and the GDPR guide's data-inventory section points here.

**`users`** — one row per account:

- Identity: `id`, `email` (unique), `display_name`, `role` (default `owner`), `created_at`.
- Credentials: `password_hash` (bcrypt cost 12), `recovery_code_hash` (bcrypt cost 12), `local_auth_enabled`, `auth_session_version`, `must_change_password`.
- Onboarding: `onboarding_completed`.
- Cycle preferences: `cycle_length`, `period_length`, `luteal_phase`, `auto_period_fill`, `irregular_cycle`, `unpredictable_cycle`, `age_group`, `usage_goal`, `last_period_start`, `long_period_warning_cycle_start`.
- Tracking preferences: `track_bbt`, `temperature_unit`, `track_cervical_mucus`, `track_lh_test`, `hide_sex_chip`, `hide_cycle_factors`, `hide_notes_field`, `show_historical_phases`, `shown_period_tip`, `shown_dashboard_tour_tip`, `shown_sex_settings_tip`, `shown_cervical_mucus_tip` (once-tips already shown to the account; reset by clear-data), `week_starts_on`.
- Interface: `timezone` — the last known IANA zone name observed on a request, used to resolve "today" for date-only writes. Not a secret. `interface_language` — the UI language the owner chose explicitly, in `Settings` or through the public switcher while signed in (migration 034), or, while still empty, the language the onboarding pages rendered in when onboarding completes, if the request named it (cookie or `Accept-Language`, never the `DEFAULT_LANGUAGE` fallback); re-issued as the `ovumcy_lang` cookie on every sign-in so a fresh browser keeps it. Empty means none stored, in which case the language is negotiated per request as before. Onboarding completion also sets `week_starts_on` from that language (Monday for de/es/fr/it/ru, Sunday for en). Not a secret.
- 2FA: `totp_enabled`, `totp_secret` (AES-256-GCM aad-bound under an HKDF-derived key, see *Field-Level Encryption* in [docs/security/cryptography.md](cryptography.md#field-level-encryption)), `totp_last_used_step` (RFC 6238 replay floor).
- One-time reveal consumption marks: `recovery_code_revealed_at` and `calendar_feed_revealed_at` (migration 036) — timestamps recording that the outstanding secret was shown its one time, claimed with a compare-and-set before anything renders; every write that mints a fresh secret NULLs the matching mark in the same statement. They are metadata about a secret's disclosure, not secrets themselves, and they deliberately survive `clear-data` (see *Retention and Deletion* below).
- Webhook reminders (only meaningful once the owner enables them): `webhook_enabled`, `webhook_url` (**AES-256-GCM aad-bound under an HKDF-derived key, the same field-encryption path as `totp_secret`** — it is an owner-chosen egress destination, not a display value), `webhook_notify_period`, `webhook_notify_ovulation`, `reminder_lead_days`, and the per-kind send watermarks `webhook_period_last_sent_cycle_start` / `webhook_ovulation_last_sent_cycle_start` that stop a reminder firing twice for one cycle.
- Calendar (`.ics`) feed subscription (only populated once the owner generates a feed): `calendar_feed_selector` — the non-secret lookup half of the capability token — plus `calendar_feed_verifier_mac` (keyed HMAC-SHA256 under a `SECRET_KEY`-derived label, the value the endpoint actually compares) and the legacy `calendar_feed_verifier_hash` (bcrypt, still written for rollback and still accepted for rows created before migration 032), and `calendar_feed_last_polled_on` (migration 040) — the owner's calendar day of the most recent successful, token-verified poll, day granularity only, no IP or user agent, cleared with the selector and not included in the data export. This is the one sanctioned bearer-token surface; see *Calendar feed subscription* in `SECURITY.md`.

**`daily_logs`** — one row per (user, calendar day). Dates are stored as UTC midnight and rendered in the user's timezone at read time.

- Period: `is_period`, `cycle_start`, `is_uncertain`, `flow` (`none|spotting|light|medium|heavy`).
- Wellbeing: `mood` (signed scale), `sex_activity` (`none|protected|unprotected`), `bbt` (nullable float, unit selected per account; NULL = not measured), `cervical_mucus` (`none|dry|moist|creamy|eggwhite`), `pregnancy_test` (`none|negative|positive`), `lh_test` (`none|negative|positive`; stored and shown only, never read by the cycle or ovulation estimates and never carried by an egress).
- `cycle_factor_keys` (JSON list), `symptom_ids` (JSON list, references owner-managed symptoms), `notes` (free text).
- The string value domains listed above (`flow`, `sex_activity`, `cervical_mucus`, `pregnancy_test`, `lh_test`) are normalized and validated in `internal/services`, not by DB `CHECK` constraints — the columns are plain `TEXT`. (An early `flow` `CHECK` omitted `spotting` and was dropped in migration 003.)

**`symptom_types`** — owner-managed symptom catalog with archive support: `name`, `icon`, `color`, `is_builtin`, soft-archive flag.

**`oidc_identities`** — populated only when OIDC is enabled. `(issuer, subject) → user_id` link plus `created_at`, `last_used_at`. Rows carry `FOREIGN KEY ... ON DELETE CASCADE` on `users.id`.

**`oidc_logout_states`** — short-lived per-session OIDC end-session metadata (`end_session_endpoint`, `id_token_hint`, `post_logout_redirect_url`). Keyed by `session_id` with `expires_at`, set to a hard 7-day TTL (`defaultOIDCLogoutStateTTL`, `internal/services/oidc_logout_state_service.go`) regardless of what the provider requests. Gained a `user_id` column in migration 031 (not foreign-keyed) so every row can be resolved to its owner; migration 033 deleted the unattributed rows written before 031, so no NULL-`user_id` row exists. Every row still ages out on that TTL. The `id_token_hint` is stored AEAD-sealed under `SECRET_KEY` and bound to the row's `user_id`, never as the token itself, so a dump or backup of the database alone carries no usable ID token; a value that does not open is dropped and that sign-out completes locally. Migration 044 deleted every row written before the seal.

**`register_pickup_tokens`** — opaque single-use nonces for the post-register pickup flow, carrying a required `user_id` (not foreign-keyed) since creation. 5-minute TTL; rows also expire and become unreachable on their own.

**`app_state`** — process-level key/value operational bookkeeping (migration 028), not scoped to any `user_id` and holding no personal or health data. Its keys record things like the built-in reminder scheduler's last-completed-run date (restart safety and current-day catch-up); the table is a general-purpose store, so further operational keys land here as they appear.

**Not stored**: analytics, telemetry, third-party identifiers, advertising attribution, error reports, or per-action audit history. Per-action security-event logging is **off by default** and can be toggled per deployment via `AUDIT_LOG_ENABLED` — see [Logging Policy](logging.md).

## Retention and Deletion

**`POST /api/v1/users/current/data-wipe`** (`Settings → Clear data`) wipes per-account health data while keeping the account active:

- Deletes every `daily_logs` row for the user.
- Deletes every user-defined row in `symptom_types` (built-in symptoms remain).
- Resets cycle and tracking preferences to documented defaults, and blanks the stored `timezone` — the last observed IANA zone is part of the health-adjacent residue the wipe clears.
- **Disarms webhook reminders**: clears `webhook_enabled`, blanks the encrypted `webhook_url`, resets `reminder_lead_days` and the per-kind opt-ins to their defaults, and clears both send watermarks so no reminder fires against the freshly emptied account.
- **Revokes the calendar feed**: NULLs `calendar_feed_selector`, both verifier columns and the last-polled day, so a subscribe URL issued earlier stops resolving and answers `404`. Calendar clients holding it need a fresh URL from Settings.
- Atomically bumps `auth_session_version`, invalidating every other auth cookie for the account. The bump is a compare-and-set from the version the requesting session carries: when a revocation committed after the request was authenticated (a sign-out everywhere, another device's password change), nothing is erased and the originating device is signed out. Otherwise the originating device is re-issued a fresh cookie inline so the user stays signed in there.

`clear-data` does **not** touch email, password hash, recovery code hash, role, display name, OIDC identity links, TOTP state, onboarding status, or the interface language (`interface_language`) — the language the owner reads the product in is not part of the health record, and resetting it would answer a wipe by switching the interface back to the operator default. The two reveal consumption marks also stand, and for a sharper reason than bookkeeping: NULL is the **armed** value, so resetting them here would answer a wipe by re-arming a reveal for a sealed cookie the client may still hold — only the write that mints a fresh secret clears a mark. Account deletion removes the row, and with it every column named here.

**`DELETE /api/v1/users/current`** removes the account entirely:

- Deletes every `daily_logs` row for the user.
- Deletes every `symptom_types` row for the user (including built-ins).
- Deletes every `oidc_identities`, `register_pickup_tokens`, and `oidc_logout_states` row for the user explicitly, then deletes the `users` row itself. `oidc_identities` also carries `ON DELETE CASCADE`, but the deletion is performed explicitly so erasure stays complete even if foreign-key enforcement is ever disabled, and so `register_pickup_tokens` (which has no foreign key) is removed rather than left to expire. `oidc_logout_states` gained a `user_id` column in migration 031, and migration 033 deleted the unattributed rows written before it — every row is attributable, so this explicit per-user delete covers the whole table.

Rows written before migration 031 carried a NULL `user_id` the per-user delete could never match; migration 033 removed them, so no unattributed row remains. Live rows are additionally bounded by their own 7-day TTL.

On SQLite every connection runs with `secure_delete` on, so both operations overwrite the erased rows with zeros instead of leaving them readable in the file's free pages until reused (`TestSQLiteErasureLeavesNoRemnantInTheFile`). The write-ahead log may hold the pre-erasure pages until its next checkpoint overwrites them, and a backup taken before the erasure still holds what it held — removing those copies is the operator's step. On Postgres a deleted row stays in its table file as a dead tuple until vacuum reclaims the space; the server never serves it again, but the bytes are not zeroed.

Neither operation reaches the log. With `AUDIT_LOG_ENABLED=true` the audit stream records the account's `user_id` and role on every audited request a signed-in owner makes, and an accepted account deletion is itself audited — `settings.delete_account` with outcome `success`, under the erased account's `user_id` — after its rows are gone. A few always-on operational lines name a `user_id` too ([Logging Policy](logging.md)). Ovumcy writes these lines to the process log and never ships, rotates or deletes them, so whatever the container runtime, journald or a log collector already holds outlives the erasure; pruning it is the operator's step, like the WAL and backup copies above.

Both operations require fresh re-authentication. An account with a local password confirms through `validateSettingsActionPassword`. An account provisioned through OIDC has no password to confirm with, so it confirms at the provider instead: `POST /api/v1/users/current/data-wipe/step-up` and `POST /api/v1/users/current/deletion/step-up` mint a purpose-bound step-up, and the erasure runs in the `/auth/oidc/callback` that returns from it. The confirmed operation rides in the sealed step-up state, not in the callback request. An account that *has* a local password is refused those endpoints, so the SSO route can never stand in for a password gate that applies.

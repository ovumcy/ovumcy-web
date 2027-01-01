# Upgrading From Releases Before v3.0.0

Notes for instances that still run, or are upgraded straight from, a release older than v2.5.0, and the downgrade entries for migrations that shipped before v3.0.0. If you run v2.5.x or later you need none of this: use the [Safe Upgrade Procedure](self-hosted.md#safe-upgrade-procedure) and [Upgrading to 3.0.0](self-hosted.md#upgrading-to-300) in the operations guide.

Coming from an older release, read every section below that is newer than the version you run, then the v3.0.0 notes, before the first start. That start applies the migrations of every release in between, in order.

## Contents

- [Known issues in 2.0.0](#known-issues-in-200)
- [Upgrading from v1.9.x to 2.0.0](#upgrading-from-v19x-to-200)
- [Upgrading from v2.0.0: what 2.1.0 fixes](#upgrading-from-v200-what-210-fixes)
- [Upgrading from v2.3.x or earlier: cookie prefixes](#upgrading-from-v23x-or-earlier-cookie-prefixes)
- [Downgrading past a migration older than 053](#downgrading-past-a-migration-older-than-053)

## Known issues in 2.0.0

Three defects in v2.0.0 are fixed in 2.1.0. Upgrade; the steps below keep a v2.0.0 instance safe until you do, and none of them needs a different image.

**1. Run the container only with a fence volume, and never recreate it without one.** The bundled compose files already do this: a read-only root filesystem, and the `ovumcy_fence` volume at `/app/fence` beside `ovumcy_data`. Keep both. Started with plain `docker run` — or from Portainer, Watchtower, or a Kubernetes pod without `readOnlyRootFilesystem` — with no volume at `/app/fence` and a writable container filesystem, v2.0.0 does **not** refuse to start as [Calendar Feed Restore Fence](self-hosted.md#calendar-feed-restore-fence) says it does. It writes the fence file into the container's own filesystem, which is discarded the next time the container is recreated (an image update, or `docker rm` followed by `docker run`). Every recreation then reads as a restore, and revokes every local password and recovery code, signs every owner out, clears every stored webhook endpoint and disarms every calendar feed. Fixed in 2.1.0: the image refuses that start instead, naming `CALENDAR_FEED_FENCE_PATH`, and writes nothing. On v2.0.0, run it read-only, with both volumes, the way the compose file does:

```bash
docker run -d --name ovumcy \
  --read-only --tmpfs /tmp \
  -v ovumcy_fence:/app/fence \
  -v ovumcy_data:/app/data \
  --env-file .env \
  --init --security-opt no-new-privileges:true --cap-drop ALL \
  -p 127.0.0.1:8080:8080 \
  --restart unless-stopped \
  ghcr.io/ovumcy/ovumcy-web:v2.0.0
```

`--read-only` is what turns a forgotten fence volume back into a refused start. Every later `docker run` for this instance carries `-v ovumcy_fence:/app/fence` again.

An instance that has already lost its passwords this way recovers in three steps: recreate the container with the fence volume as above; let it start once more, which reads one last restore and revokes once more; then set a new password for each account with `docker exec -it ovumcy /app/ovumcy reset-password <email> --full` (on compose, `docker compose exec ovumcy /app/ovumcy reset-password <email> --full`). `--full` also removes the account's OIDC identity links and TOTP enrollment, so no account has another way in; under `OIDC_LOGIN_MODE=oidc_only` also run `ovumcy link-oidc-identity <email> --issuer <issuer> --subject <subject>` (confirm the subject with the identity provider; the backup's `oidc_identities` table is a hint only, because a link an intruder added would be re-created from it), and owners re-enroll TOTP from settings after the reset. From then on, restarts and recreations revoke nothing.

**2. Take backups only with the server stopped.** In v2.0.0 every revocation — a sign-out, a password change or reset, a recovery-code regeneration, a TOTP or OIDC link change, a calendar-feed revocation, a webhook removal, an account deletion — advances the restore fence and writes the revocation itself in two separate commits. A backup taken between the two, such as an atomic snapshot of the live data volume or a `pg_dump` of a running database, restores without being recognised as a restore and brings back the credential that was being revoked. The operator commands `ovumcy users delete`, `ovumcy reset-password`, `ovumcy webhook set`, `ovumcy users set-email` and `ovumcy link-oidc-identity` open the same window, wider. Fixed in 2.1.0: every one of those writes puts the new token in the fence file first and then commits the database marker and the revocation in one transaction, so a backup of the server's database can no longer hold the marker without the revocation beside it. The two rules below stay on every version all the same — an operator command running beside the server can still produce a copy that agrees with the fence file and lacks the command's own write ([Calendar Feed Restore Fence](self-hosted.md#calendar-feed-restore-fence) explains how) — and a v2.0.0 backup taken online stays unsafe after you upgrade:

- Stop the app before every backup — `docker compose stop ovumcy`, which leaves the bundled Postgres container running for `pg_dump` — make sure none of those five commands is running, and start it again once the backup is written. [Backup and Restore Contract](self-hosted.md#backup-and-restore-contract) and [Docker Named Volume Backup](self-hosted.md#docker-named-volume-backup) state the same rule.
- Restore a backup that was taken while the server ran — on any version — with the fence file removed, as [Restoring a backup taken online](self-hosted.md#restoring-a-backup-taken-online) describes. The next start then reads a restore and revokes the restored access — every owner is signed out, every local password and recovery code is revoked, every stored webhook endpoint is cleared and every calendar feed is disarmed. From 3.0.0 the restore also deletes every OIDC identity link and clears every TOTP enrollment; a 2.x release keeps them, including any removed after the backup point, which is why the next step uses `--full` for every account: set a password for each with `ovumcy reset-password <email> --full`, which removes both, and under `OIDC_LOGIN_MODE=oidc_only` link the identity again with `ovumcy link-oidc-identity <email> --issuer <issuer> --subject <subject>` (confirm the subject with the identity provider; the backup's `oidc_identities` table is a hint only, because a link an intruder added would be re-created from it). With the app stopped, after the database restore and before the next start, remove the file from the volume mounted at `/app/fence` — `ovumcy_fence` on the base compose file and the `docker run` above; on the example stacks `docker volume ls` shows it with the compose project prefix, such as `postgres_ovumcy_fence`:

```bash
docker run --rm -v ovumcy_fence:/fence alpine:3.24.1 rm -f /fence/calendar-feed.fence
```

**3. Check the date before you record a day.** After you sign out, or in a browser that has never signed in, the first page of the new session can show today's date in the server's time zone (`TZ`; UTC in the container image unless you set it) instead of the time zone in your account settings. A day saved from that page lands on the neighbouring date. Check the date the dashboard shows as today before you write an entry.

## Upgrading from v1.9.x to 2.0.0

Read this before the first start of v2.0.0 or later on a database a v1.9.x release wrote. The [Safe Upgrade Procedure](self-hosted.md#safe-upgrade-procedure) still applies; these are what a v1.9.2 deployment meets on that start.

- **Every armed calendar feed stops working, once.** A subscription armed under v1.9.2 or earlier predates migration `032`, so it carries no keyed verifier, and nothing records which `SECRET_KEY` minted it. The first start disarms all of them before it accepts a request and names the count in the startup log ([Secret Handling and Rotation](self-hosted.md#secret-handling-and-rotation)). Tell the owners on the instance to generate a new subscribe URL from `Settings → Calendar feed` and replace it in their calendar app. Later upgrades do not repeat this.
- **Replace the compose file** (step 3 there). A v1.9.2 compose file has no `ovumcy_fence` volume, and a start without a usable fence is refused. `CALENDAR_FEED_FENCE_OPTOUT=true` starts it anyway, at a price: every start disarms every armed feed, and since nothing can then tell a restore from a restart, a restored backup brings back the sessions, passwords, authenticators, SSO links and webhook endpoints it held ([Calendar Feed Restore Fence](self-hosted.md#calendar-feed-restore-fence)). Mount the fence; the opt-out is for an instance that cannot have one.
- **A fence directory the container cannot write to stops the start too.** A bind-mounted directory the container user can read but not write — or a full disk — is refused on the first start. That refused start writes no fence state and touches no account, but the release's pending schema migrations run before the fence is checked, so they are already applied. Fix the directory's owner or permissions (or free the space) and start again: that start is an ordinary first start, and every owner keeps their password and sessions.
- **A `.env` that v1.9.2 accepted can stop the start.** The error names the key and the value:
  - `COOKIE_SECURE`, `HSTS_ENABLED`, `TRUST_PROXY_ENABLED`, `WEBHOOK_BLOCK_PRIVATE_ADDRESSES`, `AUDIT_LOG_ENABLED` and `OIDC_ENABLED` accept only `1`/`true`/`yes`/`on` or `0`/`false`/`no`/`off`. v1.9.2 replaced anything else with the default without stopping.
  - With `TRUST_PROXY_ENABLED=true`, every `TRUSTED_PROXIES` entry must be a CIDR range or an IP in canonical form (`2001:db8::1`, not `2001:DB8::1`), and no IP may appear twice. v1.9.2 dropped a bad range and kept an IP it could never match.
  - `CALENDAR_FEED_FENCE_PATH` must be an absolute path.
  - Settings a v1.9.2 compose file never forwarded reach the app once the file is replaced, so a stale value in `.env` — `REGISTRATION_MODE=closed` beside `OIDC_ENABLED=true` and `OIDC_AUTO_PROVISION=true`, for one — can refuse the first start.
- **`RATE_LIMIT_*` values outside the new ranges fall back to the default.** v1.9.2 applied any positive number; now each has a ceiling and a window range ([Advanced knobs](self-hosted.md#advanced-knobs)), and a value outside it is logged at boot and replaced by the default. A budget widened past its ceiling therefore comes back at the stricter default. Read the startup log for `invalid RATE_LIMIT_` lines.
- **Webhook delivery to private addresses is blocked by default unless `REGISTRATION_MODE=closed`** (`WEBHOOK_BLOCK_PRIVATE_ADDRESSES`, see [Advanced knobs](self-hosted.md#advanced-knobs)). An instance whose owners deliver to a LAN ntfy, Gotify or Home Assistant sets it to `false` or closes registration.

- **`GET /api/v1/stats/overview` can name a new suppression reason, `bleeding_outside_cycle_start`.** It is published on the day a period is recorded outside the episode that opened the running cycle, and the day after, while the fertile window and the ovulation date are withheld. A client that branches on `suppression.reasons` should treat an unknown value as "withheld" rather than as an error. In the same release a start marked with "Mark anyway" (an uncertain start) counts as no mark instead of withholding the bleeding episode it sits in, so cycle starts recomputed from an existing history can move ([docs/cycle-prediction.md](cycle-prediction.md)).

- **`GET /api/v1/stats/overview` no longer reports `fertile` as a `current_phase`.** v1.9.2 returned it on fertile-window days; from 2.0.0 the phase is one of `menstrual`, `follicular`, `ovulation`, `luteal` or `unknown`, and whether today falls inside the estimated fertile window is the separate field `current_fertility` (`fertile`, `outside_estimated_window` or `unknown`). A client that switches on `current_phase == "fertile"` never matches again: read `current_fertility` instead.

## Upgrading from v2.0.0: what 2.1.0 fixes

2.1.0 fixes the issues known in 2.0.0:

- **A container without the fence volume is refused.** v2.0.0 started under plain `docker run` on a writable container filesystem with no volume at `/app/fence`, kept the fence inside the container, and revoked every local password, recovery code, session and webhook endpoint on each recreation. 2.1.0 refuses that start, naming `CALENDAR_FEED_FENCE_PATH`, and writes nothing. The base compose file already mounts both volumes; a `docker run` needs `--read-only --tmpfs /tmp -v ovumcy_fence:/app/fence -v ovumcy_data:/app/data`.
- **Revocations commit atomically with the fence marker**, so a backup taken with the server stopped restores correctly. Still back up only with the server stopped, and with no state-changing `ovumcy` command running: a copy taken while the server ran, on any version, is restored with the fence file removed ([Restoring a backup taken online](self-hosted.md#restoring-a-backup-taken-online)).
- **"Today" follows the owner's saved timezone** on the first page of a session, instead of the server's date.

## Upgrading from v2.3.x or earlier: cookie prefixes

With `COOKIE_SECURE=true`, the session, CSRF, language and timezone cookies carry the `__Host-` prefix (`__Secure-` for the OIDC callback, step-up and logout-bridge cookies). **Every browser is signed out once** on the first request after the upgrade: the old `ovumcy_auth` is no longer read, and the server expires it. Tell the owners on the instance to sign in again; nothing is lost. A reverse proxy or API client that reads or sends a cookie by name must use the prefixed name. An instance with `COOKIE_SECURE=false` keeps the unprefixed names and is not signed out.

## Downgrading past a migration older than 053

[Downgrade Caveats](self-hosted.md#downgrade-caveats) in the operations guide holds the rule: migrations are forward-only, and a binary from v2.0.0 on refuses a database a newer release has migrated. These are the entries for migrations and one-time passes that shipped before v3.0.0. They matter when you go back to a release older than v2.5.0, or start a pre-2.0.0 binary, which has no such check. Where an entry describes deleting a row from `schema_migrations` by hand, every row newer than the older binary would have to go too; that is not a supported downgrade.

- **Migration `019_canonicalize_date_fields_utc.sql` (v0.6.x baseline)** rewrites `daily_logs.date` and `users.last_period_start` so the stored values are UTC-midnight. Versions newer than 019 assume that invariant in their calendar/range queries. If you downgrade to a binary that predates 019 and then continue writing data, the new (older) binary may persist non-canonical timestamps; a subsequent re-upgrade will then see a mix of canonical and non-canonical rows and calendar views can drift by a timezone offset until the rows are normalized. Treat a downgrade past 019 as a one-way operation unless you also restore the database from a pre-019 backup. Going the other way, a SQLite database that holds two entries for one day is refused by this migration: [Two entries for one day](self-hosted.md#two-entries-for-one-day-from-v093-or-older).

- **Migration `022_register_pickup_tokens.sql` (v0.9.5)** introduces server-side single-use tracking for the `ovumcy_register_pickup` cookie. A downgraded binary that predates 022 still issues registration pickup cookies but does not insert rows into `register_pickup_tokens`. If you then re-upgrade, new registrations issued by the older binary cannot be exchanged on the welcome endpoint — the user falls through to `/login` and must re-register or sign in normally. This is a UX trade-off, not a security regression.

- **The one-shot luteal-phase recompute** is not a migration but changes stored data on the same boot, so it belongs in the same list. The personalized luteal-phase estimate in `users.luteal_phase` used to be measured one day too long, which moved the predicted ovulation date and both fertile-window edges a day earlier for owners who had logged enough BBT or cervical-mucus signal to earn one. The first boot of the corrected version recomputes that column from each owner's own logs and records a marker in `app_state` once it has been through every account without a failure, so it normally runs exactly once; an account it could not read or write is skipped and picked up by the next boot, and the startup line reports how many. Nothing an owner typed is touched: the column has no input surface and is derived from the day logs alone. A downgrade does not restore the previous values and does not need to — the older binary re-derives the column under its own convention the next time the owner saves a day or restores an export, and until then the only difference is a prediction one day apart. Restore from a pre-upgrade backup only if you need the previous values back immediately.

- **Migrations `032`, `034` and `035` are plain additive schema changes** — a nullable calendar-feed verifier column beside the one it replaces, an interface-language column defaulting to "never chosen", and a column DEFAULT restated on PostgreSQL only. An older binary ignores all three and keeps working; `032` in particular leaves the previous `calendar_feed_verifier_hash` column in place and still written, precisely so a rollback keeps verifying every existing feed token. As schema changes there is nothing to do in either direction. That same property is what the last entry of this list is about: a rolled-back binary still honours the feed tokens, and it also changes them without the fence knowing.

- **Migration `033_purge_unattributed_oidc_logout_states.sql` deletes rows**, one of two migrations in this range that do (`044` below is the other). They are pre-031 OIDC logout states with a NULL `user_id`, which account deletion could never reach and which expire on their own within 7 days. A downgrade does not bring them back and does not need them: nothing reads a logout state after its TTL, and their absence is the point of the migration. No owner data is involved.

- **Migration `036_secret_reveal_consumption_marks.sql` is additive, but a downgrade turns off what it enforces.** The columns record that the recovery code and the calendar-feed subscribe URL have been shown once. A binary that predates 036 does not write them, so while you are downgraded a client that kept the sealed reveal cookie can be shown either secret again. Re-upgrading resumes recording from that moment; it cannot know about a reveal that happened while the older binary was running. Treat a downgrade past 036 as a window in which "shown exactly once" is not enforced, and rotate the calendar feed afterwards if that matters to the owners on the instance.

- **Migration `038_webhook_config_version.sql` is additive with the same shape of gap.** The counter lets a reminder pass tell a stale delivery snapshot from the current one. An older binary does not bump it, so while you are downgraded a notify pass can still deliver against a configuration the owner changed mid-pass. The column keeps its value across the downgrade and the protection resumes on re-upgrade.

- **Migration `037_symptom_name_uniqueness.sql` is downgrade-safe and upgrade-fragile, which is the reverse of the entries above.** The index it adds is simply ignored by an older binary — except that the index is still enforced by the database, so a duplicate name an older binary would have answered with "symptom name already exists" comes back to it as an unrecognized constraint error instead. Going the other way is where it bites: if the database already held two symptoms one account had under the same name, the upgrade refuses this migration and the instance does not start. That is deliberate and loses nothing, and it has its own runbook — [Duplicate rows that refuse a migration](self-hosted.md#duplicate-rows-that-refuse-a-migration).

- **Migration `039_delivery_mark_and_feed_key_epoch.sql` is additive and carries two independent columns.** One records when a webhook delivery was actually accepted, the other pins the key regime a calendar-feed token was minted under. An older binary writes neither: while you are downgraded, delivery times stop being recorded, and a feed token minted by the older binary carries no per-token epoch. The re-upgrade does not disarm such a token for that reason: nothing reads the per-token column at boot, and the boot-time check compares the key epoch kept in `app_state`, which still matches when `SECRET_KEY` is unchanged. A token the older binary minted either verifies through its stored hash and is served — its keyed verifier is filled in on that first poll — or stops resolving because a keyed verifier left from an earlier mint no longer matches. Neither brings back a URL an owner had revoked. Nothing is lost that an owner typed.

- **Migration `041_auth_session_version_legacy_backfill.sql` backfills every `users.auth_session_version` at or below 0 to 1**, the value every account has carried since migration 008 unless the row was hand-edited or arrived via a restore that predates it. Once 041 is recorded, a release older than v2.0.0 starts against it without noticing (it has no newer-schema check, see above), and no release refuses a database for 041 alone, because the check and 041 first ship together in v2.0.0. To make the database read as it did before 041 anyway, delete the `041` row from `schema_migrations` — 041 is idempotent, so the next boot on the newer binary simply re-applies it — or restore a pre-upgrade backup. Separately: if you ever hand-edit `auth_session_version` back to 0 or below on a running instance, every compare-and-set write that revokes sessions (password change, recovery-code regeneration, TOTP re-enrollment, clear-data, OIDC identity link/unlink) refuses on that account until a sign-out-everywhere or logout bumps the counter past 0; a `+1` write landing on such a row in the meantime revokes nothing, because the session check already reads any value at or below 0 as 1. Never hand-edit this column.

- **Migration `040_calendar_feed_last_polled_on.sql` is additive.** It records the calendar day a feed was last polled, for the owner's egress ledger. An older binary neither writes nor resets it, so while you are downgraded polls go unrecorded, and a link the older binary mints — rotated in place, or minted fresh after a revoke — keeps the previous link's date until the owner generates a new link on the re-upgraded release (either kind stops verifying after the re-upgrade — see `043` below). Nothing grants or keeps access through this column.

- **Migration `042_daily_logs_auto_filled.sql` is additive, but an older binary leaves a stale mark behind.** It marks which period days the auto-fill wrote. An older binary does not write it, so days it creates carry no mark, and un-ticking a period start after the re-upgrade judges those days by flow, as it judged every day before 042 (from 3.1.0 on, such days stay). It does not clear the mark either: a day this release's auto-fill wrote (`auto_filled = 1`) and the owner then edited under the older binary still reads as auto-filled after the re-upgrade. If the edit set only the period flag or the flow, un-ticking the period start that day belongs to clears that day's period and flow. Any other field the owner filled in — mood, symptoms, notes, BBT, cervical mucus — still keeps the day. After a downgrade, check the days following a period start before un-ticking it, or restore a pre-upgrade backup.

- **Migration `045_calendar_feed_prediction_spans.sql` is additive.** Its two columns hold a feed
  link's period-span and fertile-window choices, both false by default. A v2.x binary refuses a
  database a newer release has migrated (the newer-schema check above), so a downgrade means restoring
  a pre-upgrade backup, which has no such columns. If the `045` row is deleted from
  `schema_migrations` by hand instead, the older binary ignores the columns and serves single
  estimated days, but a link it mints keeps the previous link's choices after the re-upgrade:
  generate a new link then.
- **Migration `046_cycle_day_reminders.sql` is additive.** It adds the cycle-day reminders table and one
  column on `users`. A downgrade means restoring a pre-upgrade backup, which lacks reminders created
  after it was taken.
- **Migration `047_daily_logs_lh_test.sql` is additive.** It adds each day's LH test result
  (`none` by default) and the account's "Show LH test field" switch (off by default). A v2.x binary
  refuses a database a newer release has migrated (the newer-schema check above), so a downgrade means
  restoring a pre-upgrade backup, which has no LH results recorded after it was taken. If the `047`
  row is deleted from `schema_migrations` by hand instead, the older binary ignores both columns:
  it neither shows nor exports the stored results, and deleting a day, clearing data or deleting
  the account still removes them with the day rows.
- **Migrations `048`–`051` are additive; a downgrade loses what they record.** A v2.x binary refuses a
  database a newer release has migrated, so a downgrade means restoring a pre-upgrade backup, which lacks
  everything written after it was taken. If the rows are deleted from `schema_migrations` by hand
  instead, the older binary ignores the columns, and deleting a day, clearing data or deleting the account
  still removes them with the day rows. `048` adds three per-account "shown once" tip flags
  (dashboard tour, sex settings, cervical mucus), so the tips show again. Deleting only the `048` row
  and re-upgrading is safe: the runner skips an `ADD COLUMN` whose column already exists. `049` adds the per-day
  "exclude this temperature from shift detection" flag: an older binary reads every excluded reading
  again, so a shift can move or appear. `050` adds the "Temperature details" switch (off by default) and,
  per day, the reading's time of day, measurement site and new-thermometer marker; the readings themselves
  are untouched. `051` splits cervical mucus into sensation and appearance and backfills both from
  `cervical_mucus`, which is still written from the pair on every save, so an older binary keeps its
  one-field view and only the split detail is lost.
- **Migration `052` is a data fix with no schema change.** It gives a day whose `cervical_mucus`
  differs from the vocabulary only in case or surrounding whitespace (`Eggwhite`, ` dry`), a value
  only a hand edit or an import that bypassed validation can store, the sensation and appearance
  `051` gives the canonical value, and stores that value in lowercase. The original spelling is not
  kept. A binary whose newest migration is `051` refuses the database once `052` is recorded:
  restore the pre-upgrade backup, or delete the `052` row from `schema_migrations` by hand, which
  keeps the fixed days and is safe to re-upgrade over (the replay matches no row).

- **The session epoch (v2.3.0) is not a migration, and a restore under an older release bypasses
  it.** The first start of v2.3.0 signs every owner out once. An older release ignores the epoch,
  so a backup restored while it runs leaves the stored epoch unrotated, and after the re-upgrade
  sessions from before that restore are accepted again. After any restore done under an older
  release, delete the epoch before starting v2.3.0 or later
  (`DELETE FROM app_state WHERE key = 'auth_session_epoch';`, the same on SQLite and Postgres);
  that start signs everyone out once more.
- **Migration `043_calendar_feed_detailed_titles.sql` is additive.** The column holds the owner's opt-in to name "Period (estimate)" and "Ovulation (estimate)" in the feed's event titles; the older binary ignores it and serves neutral titles. Every revoke and disarm on this release clears the flag, so a link the older binary mints after such a revoke serves neutral titles after the re-upgrade. A link the older binary rotated in place, or minted after its own revoke, is different: the older binary never touches the keyed verifier this release wrote for the previous link, so after the re-upgrade the new link no longer verifies and answers 404. **If a binary older than v2.0.0 rotated a feed, the owner generates a new link after the re-upgrade** from `Settings → Calendar feed`.

- **Migration `044_purge_cleartext_oidc_logout_states.sql` deletes every OIDC logout state, and a downgrade past it needs one manual step in each direction.** From this release on, the `id_token_hint` in `oidc_logout_states` is stored sealed under `SECRET_KEY` and bound to its owner; 044 removes the rows an earlier release wrote in cleartext. A binary older than 044 reads the column as cleartext, so it would send the sealed value to the provider as the hint, and every row it writes holds the provider's ID token in cleartext again for up to 7 days. Neither direction loses owner data — a session without a logout state simply signs out locally. **Run `DELETE FROM oidc_logout_states` against the database when you downgrade past 044, and again right after the re-upgrade**: the first stops the older binary from sending sealed values, the second removes the cleartext rows it wrote (044 is already recorded, so the re-upgrade does not re-apply it; the server refuses those rows but does not purge them until each one is read or expires).

- **The calendar-feed key-epoch sentinel is not a migration and does not roll back.** The first start of a release that carries it disarms every armed feed row minted before migration 032 (see [Secret Handling and Rotation](self-hosted.md#secret-handling-and-rotation)). A downgrade does not bring those subscriptions back — the rows were cleared, not hidden — and the owners re-generate a subscribe URL from Settings on whichever version they end up on.

- **A release older than v2.0.0 can undo what the calendar-feed fence protects.** Those releases have no restore fence, so a feed an owner revokes or rotates while one runs against your database — or one removed by `reset-password`, account deletion or clear-data — leaves nothing in the fence file. The sequence that bites is two unsupported steps in a row: v2 arms a feed and takes a backup, you then run the older binary on that database and the owner revokes the feed there, and later you restore that backup and start v2 with the same `SECRET_KEY` and the same fence file. Both fence halves agree, so nothing is disarmed, and the revoked subscribe URL serves data again. Nothing in the restored data can show it, so this is the operator's step: **if a binary older than v2.0.0 ran on the post-upgrade database, delete the fence file before upgrading again** — run `docker compose down` (without `-v`, which would also delete the database volume), then `docker volume rm` the `ovumcy_fence` volume (`docker volume ls` shows its full name, which the stack's project name prefixes). Stopping the container is not enough: Docker refuses to remove a volume while a stopped container still references it, and the `down` is what releases it. The image has no shell, so there is no command to delete the file from inside the volume. The next start finds the file missing against a database that records one, reads that as a restore, and disarms every armed feed once; owners re-generate their subscribe URLs from `Settings → Calendar feed`. This is a known gap, not a promise the fence keeps.

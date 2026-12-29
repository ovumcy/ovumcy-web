# Incident Response Runbook

_For the operator of a self-hosted instance who suspects that an account, a secret or the host has been compromised._

This is the order to work in, and the lever each step uses. The mechanisms behind the levers are in [Self-Hosted Operations Guide](self-hosted.md), and the data-protection duties that follow a confirmed breach are in [GDPR Operator Guide → Breach Notification](gdpr.md#breach-notification-art-33). Commands assume the bundled compose stacks, where `ovumcy` is the service name; use your own volume names where they differ (see [Docker Named Volume Backup](self-hosted.md#docker-named-volume-backup)).

## Before an incident

Two settings decide how much you can learn afterwards, and neither helps once the incident has begun:

- **Enable the audit stream before you need it.** `AUDIT_LOG_ENABLED=true` writes `security event:` lines from the restart that turns it on, and cannot cover anything earlier. With it off, sign-ins, resets, exports and changes to an account leave a short `account event:` line that does not say whose account it was, and a tampered or revoked session cookie leaves no line a review can find. The stream carries `user_id` and role, so keep it as carefully as the database ([Logging Policy](security/logging.md#logging-policy)).
- **Bound and keep the container logs on purpose.** The shipped compose files cap each container's log at five 10 MB `json-file` files and drop older lines; raise the limits or ship the log elsewhere if you must look back further. See [Log retention](self-hosted.md#container-hardening-and-resource-limits).

## Triage

Decide what happened and how far it reaches before you change anything: every lever below is visible to the attacker, and several of them destroy evidence. Read the container log (`docker compose logs --timestamps ovumcy`) and the reverse-proxy's access log for the period in question.

The fragments below are written as the default text format prints them. **With `LOG_FORMAT=json` the audit fragments look different**, and a search or an alert that keeps the text spelling finds nothing:

| On this page | With `LOG_FORMAT=json` |
| --- | --- |
| `security event:` | `"stream":"audit"` |
| `action="auth.login"`, `outcome="denied"`, any other `key="value"` | `"action":"auth.login"`, `"outcome":"denied"`. The keys stand in alphabetical order, so match each one by itself, not two side by side |
| a status such as `401` | `"status":401` on a line with `"stream":"access"` |
| an always-on fragment such as `rate limit reached:` | the same text, inside `"message"` |

[Format](security/logging.md#format) has an example of each line.

Lines that are **always on**, whatever `AUDIT_LOG_ENABLED` says. Search for the literal fragment:

| Fragment | What it tells you |
| --- | --- |
| a run of `POST` on `/api/v1/sessions` with `303` or `401`, then `rate limit reached: method=POST path=/api/v1/sessions` or `auth budget refused: scope=login` | Password guessing or credential stuffing. **The status alone does not show it:** a wrong password sent from the sign-in form is answered with `303`, exactly like a successful sign-in; a client that asks for JSON gets `401`. The line that does is `account event: action="auth.login" outcome="denied"`, or the same `action` on a `security event:` line with the audit stream on. The two limit lines are the sign to alert on. No account appears in the default log, so guessing against one account and spraying across many look the same; the source address comes from your reverse-proxy's log. |
| `account event:` | Written only while the audit stream is off: a sign-in, recovery, reset or sign-up, a change to how an account signs in or where its data goes, an export, a restore or an erasure, with its `outcome=` and, when refused, its `reason=`. It never says which account. The `action=` values mean what the second table below says ([the whole list](security/logging.md#account-lines-audit-stream-off)). |
| `rate limit reached:` (with `retry_after=`) | A limiter refused a request. Count by time and by the source your proxy logs; the line names no account. |
| repeated `404` on `/calendar/feed/` ending in `429` | Guessing of calendar-feed tokens. The token itself is never printed. |
| `auth budget refused: scope=` | A per-account or per-client attempt budget refused a sign-in, code or password check; `gate=` says which. The line names no account and no address. |
| `auth budget refused: scope=totp gate=` | Repeated wrong second-factor codes at sign-in. **Somebody already holds the first factor:** codes count only after the right password or a provider sign-in. Unless the owner was mistyping, treat the password as known and go to [Contain one account](#contain-one-account). To find the account, look in the audit stream for the `action="auth.2fa"` lines: they carry the `account_ref`, the same one as the `action="auth.login"` lines of that account. A run of `POST` on `/api/v1/sessions/2fa-challenge` below the limit is a weaker sign, because a request with no sign-in behind it is logged the same way. |
| `request rejected before routing:` with `method=` and `path=` | A body the server refused while reading it: `413` past the limit, `401` a large restore without a valid session, `429` one while too many were under way, `408` a body that stopped arriving. |
| `request rejected: 431`, `request rejected before routing:` without them | A request whose head did not fit the read buffer: oversized cookies, identity headers added by a forward-auth proxy, or a crafted header. Ordinary for one browser with a bloated cookie jar or right after such a proxy was set up ([troubleshooting](self-hosted.md#431-request-header-fields-too-large)); many different sources otherwise is not. |
| `connections refused:` | The server was at its limit of open connections. On a small instance that is a flood, not visitors: find the source in your reverse-proxy's log and block it there ([Open connections](self-hosted.md#open-connections)). |
| `this database is not the one this instance last wrote` | The restore fence read the start as a restore (or a recreated fence volume) and revoked sessions, local passwords, OIDC identity links, TOTP enrollments and webhook endpoints. If you did not restore a backup or lose the fence volume, someone replaced the database or the fence file. |
| `calendar-feed restore fence unavailable`, `calendar-feed restore fence armed for the first time` | The fence was missing or has just been mounted: a changed deployment. |
| `SECRET_KEY rotation detected` | The key differs from the previous start. Expected only after you rotated it. |
| `WARNING: SECRET_KEY_PREVIOUS` (or `SECRET_KEY_PREVIOUS_FILE`) `is set` | The old key is still accepted for reading stored fields. Expected only during a rotation: finish it and remove the setting. |
| `config: SECRET_KEY supplied via` | Which source the key came from on this start; a change here is a changed deployment. |
| `Ovumcy listening on` | One banner per start. A start you did not cause is a restart or recreation of the container; compare the times with your own actions and your terminal transcript. It also shows `audit_log=` and the registration mode in force. |
| `webhook notify: decrypt failed, skipping owner id=` | A stored webhook endpoint does not decrypt: the key changed and the old one is not in `SECRET_KEY_PREVIOUS`. |
| `webhook delivery skipped:` or `webhook delivery failed:` with `host=` | Reminder delivery went, or tried to go, to that host. An unexpected host is an endpoint an owner or an intruder configured. |

Lines of the **audit stream** (`security event:`), which exist only while it is on. Filter on `action="…"` and `outcome="denied"` or `"failure"`:

| Fragment | What it tells you |
| --- | --- |
| `action="auth.login"`, `action="auth.2fa"` | Sign-in and second-factor attempts, with `reason=`. |
| `action="auth.session" outcome="denied"` with `reason="revoked session"` or `reason="invalid token"` | A cookie that was revoked or forged being presented. |
| `action="auth.reset_password"`, `action="auth.recovery_start"`, `action="auth.register"`, `action="auth.register_pickup"` | Recovery, reset and sign-up flows, including replays. |
| `action="auth.oidc_callback"` | Provider sign-ins and their refusals. |
| `action="settings.session_revoke"`, `action="settings.session_revoke_others"` | With `outcome="success"`: one device, or every device but the one in use, was signed out under *Signed-in devices*. If the owner did not do it, an intruder is keeping them out. Any other outcome is an attempt that ended nothing, a wrong password for example. |
| `action="data.import"` | With `outcome="success"`: an export file was restored into the account; `added=` counts the days it wrote. A restore adds days and never changes one that is already there. |
| `action="rate_limit" outcome="blocked"` | The same refusal as `rate limit reached:`, with the part of the app in `scope=`. `scope="restore_uploads"` has no `rate limit reached:` line: it counts large restores refused because too many were already under way, and each is also a `request rejected before routing: 429` line. |
| `action="csrf" outcome="denied"` | A request that changes something came without a valid token or from another site. One now and then is a page left open for too long; a run of them is a script or a hostile page. |
| `action="data.export"`, `action="data.days_read"`, `action="settings.calendar_feed_reveal"`, `action="auth.recovery_code_reveal"` | Health data or a secret leaving the instance (`domain="health_egress"`). |
| `action="settings.webhook_update"`, `action="settings.webhook_remove"`, `action="settings.calendar_feed_generate"`, `action="settings.oidc_identity_link.confirm"`, `action="settings.oidc_identity_unlink"`, `action="settings.calendar_feed_rotate"`, `action="settings.calendar_feed_revoke"`, `action="settings.2fa.setup"` (started), `action="settings.2fa.verify"` (turned on), `action="settings.2fa.disable"`, `action="auth.password_change"`, `action="auth.recovery_code_regenerate"`, `action="auth.local_password_setup.callback"` | Changes to where data goes and to how an account signs in. |
| `action="settings.clear_data"`, `action="settings.delete_account"` | Erasures. |
| `action="access.owner_only"` with `outcome="denied"` | A signed-in request refused for its role. |
| `action="access.two_factor_setup"` with `outcome="denied"` | A signed-in request refused under `REQUIRE_TOTP=true` because the account has not set up two-factor sign-in. |

The lines of a signed-in session carry `user_id`; `auth.login`, `auth.register`, `auth.recovery_start`, `auth.2fa`, `auth.oidc_start` and `auth.oidc_callback` have no session yet and carry `account_ref` instead, a keyed hash of the login email that groups attempts on one account without naming it. On the last three it reads `unknown` when the request led to no account. Match a `user_id` to an account with `docker compose exec ovumcy /app/ovumcy users list` (its output carries email addresses: keep it out of tickets and chats). A line is never evidence of an attack alone. What you are looking for is a sequence that no owner would produce: refusals followed by a success from the same source, a webhook or sign-in-method change right after one, an export right after that.

**The operator CLI writes nothing to the server log while it runs.** `users create`, `users delete`, `users set-email`, `webhook set`, `reset-password`, `link-oidc-identity`, `reencrypt-fields` and `repair --apply` write to your terminal and to the database. Each state-changing run is recorded in the `operator_actions` table, and the next server start prints one `operator action:` line for it (time, command, outcome and account id; at most 50 lines per start, the rest on later starts). An entry you cannot match to your own work means someone else used the CLI. The journal holds no values and a restored backup rolls it back, so **keep the terminal transcript of every operator CLI command you run during an incident** (`script`, your multiplexer's logging, or a copy of the session): it is the only full record of what you changed. It will contain the addresses you typed, so store it like the logs.

## Preserve logs

Do this first and with the app still running. Evidence disappears with the container, and with the default `json-file` logging driver the container's log goes when the container does: do not `docker compose down`, recreate or upgrade the stack before the copy exists.

```bash
umask 077
mkdir -p incident && chmod 700 incident
STAMP="$(date -u +%Y%m%dT%H%M%SZ)"
docker compose logs --timestamps --no-color > "incident/logs-$STAMP.txt"
docker inspect --format '{{.Name}} created={{.Created}} started={{.State.StartedAt}} restarts={{.RestartCount}}' "$(docker compose ps -q ovumcy)" > "incident/container-$STAMP.txt"
```

Copy the reverse-proxy's access and error logs from wherever your proxy writes them, and the host's own authentication and journal logs. Do not put `docker inspect` output of the app container in the copy or in a ticket: on a stack that passes `SECRET_KEY` in the environment it prints the key.

The logs are the same sensitivity class as the database: with the audit stream on they hold `user_id`, and the proxy's access log holds source addresses. Move them off the host encrypted ([Encrypting Backups](self-hosted.md#encrypting-backups) shows the recipe) and never paste them into a public issue.

If the database itself may be evidence, stop the app and archive the data volume as in [Docker Named Volume Backup](self-hosted.md#docker-named-volume-backup) before any lever below changes rows. That archive is a plaintext copy of every health record: encrypt it, and delete it when the review is over.

## Contain one account

**If only a session was taken** (a lost phone, a browser left signed in) and nobody else knows the password, the owner can end it alone: Settings → *Signed-in devices*, then *Sign out* on that device or *Sign out all other devices*, confirmed with the current password or, on an account without one, with the identity provider. If someone else may know the password, the owner changes it instead, which signs out every other device too. Neither step removes a second factor, a linked identity, a webhook or a calendar-feed URL that the intruder may have added: have the owner check those in Settings, or use the reset below.

Otherwise, when one owner's account is the suspect, reset it from the command line. Run the command where the instance's restore fence is visible ([Calendar Feed Restore Fence](self-hosted.md#calendar-feed-restore-fence)); through `docker compose exec` on the bundled stacks it is.

```bash
docker compose exec ovumcy /app/ovumcy reset-password owner@example.com
# or, for an address that cannot be typed or is shared by two accounts:
docker compose exec ovumcy /app/ovumcy reset-password --id 7
```

The command prompts twice, echo off, for a temporary password (or reads the first line of stdin: [Running the operator CLI against the container](self-hosted.md#running-the-operator-cli-against-the-container)). Hand the temporary password to the owner over a channel other than the one the attacker may be watching.

- **Revokes:** the old password (replaced by the temporary one, which the owner must change at the next sign-in), every session of the account, and the account's calendar-feed subscribe URL.
- **Keeps** (a plain reset prints a `Kept:` line naming each one that is present): the account's two-factor sign-in, its recovery code, its linked OIDC identities and its webhook endpoint. A linked identity still signs in, and while the forced change is pending it can replace the temporary password itself. On an account with two-factor on, signing in with the temporary password (or through SSO) asks for the second factor before the page that sets the new password opens. Answered with the authenticator, the reset shows no new recovery code and the stored one stays valid. Answered with the recovery code, that code is spent and the reset shows a new one. An owner who has neither needs `--full`. The audit stream records that spend as `action="auth.2fa" outcome="recovery_code_consumed"`.

If the attacker may have had a session on the account, they may also have enrolled a second factor, linked an identity or pointed the reminder webhook at a host of theirs, and a plain reset leaves all of those in place. Run it again with `--full`:

```bash
docker compose exec ovumcy /app/ovumcy reset-password --full owner@example.com
```

`--full` additionally removes the two-factor sign-in, the recovery code, **every** linked OIDC identity and the webhook endpoint. Under `OIDC_LOGIN_MODE=oidc_only` the account then cannot sign in until `ovumcy link-oidc-identity` links an identity again. The calendar feed was already revoked; the owner generates a new URL later.

Neither form touches the other accounts, the secrets, or the database credentials.

## Stop a hostile owner

On a server shared by several people the account itself may be the problem: its owner loads the server on purpose, or points the reminder webhook where it should not go. An owner cannot read another owner's records, but memory, disk and bandwidth are shared.

1. **Shut the account, keep its data.** Run `reset-password --full` as above and do not hand the temporary password over. It ends every session at once and removes the linked identities, the recovery code, the webhook endpoint and the calendar feed. Without that password the owner cannot sign in or use `/forgot-password`, and a provider sign-in with the same email does not open the account.
2. **Close the way back in.** With `REGISTRATION_MODE=open` the same person can sign up again under another address, and with `OIDC_AUTO_PROVISION=true` a provider sign-in can create a new account. Set `REGISTRATION_MODE=first-owner`, which refuses sign-up once any account exists, set `OIDC_AUTO_PROVISION=false`, and restart. `closed` refuses sign-up as well, but it also turns off the default block on webhooks to private addresses: with it, set `WEBHOOK_BLOCK_PRIVATE_ADDRESSES=true`.
3. **Delete the account, if that is what you decide:** `docker compose exec ovumcy /app/ovumcy users delete owner@example.com`. It asks you to type `DELETE`, then erases the account and all of its health data for good. The data belongs to that person, so consider giving them a copy first. A backup made earlier still holds the account, and restoring it brings the account back.

## Contain all

Use this when you cannot say which accounts are affected: a leaked database copy, a lost backup, a compromised host, or a leaked `SECRET_KEY` that may have been used or may have left together with a copy of the database. **If the key alone leaked and nothing suggests that it was used**, skip this section and rotate it with the old value set, as step 1 of [Rotate](#rotate) describes: nobody loses a password or a second factor. The lever is the restore fence, removed on purpose, which makes the next start behave as the start after a restore.

1. Stop the app (`docker compose stop ovumcy`) and take the archive described under [Preserve logs](#preserve-logs).
2. Remove the fence file from the volume mounted at `/app/fence`, exactly as step 3 of [Restoring a backup taken online](self-hosted.md#restoring-a-backup-taken-online) shows, using the real volume name on your stack.
3. Start the app and read the startup line. It begins `calendar-feed restore fence: this database is not the one this instance last wrote` and counts what it revoked. A start that logs no such line did not read a restore: check that step 2 ran against the volume the container mounts.

**Revoked:** every armed calendar feed, every session of every account, every stored webhook endpoint, and every local password and recovery code (the account's local sign-in is switched off until you set a new password). **Kept:** the accounts and all health data. Every second-factor enrolment and every linked OIDC identity is revoked too, so no owner can sign in by themselves: run `ovumcy reset-password <email> --full` for each, and under `OIDC_LOGIN_MODE=oidc_only` also `ovumcy link-oidc-identity <email> --issuer <issuer> --subject <subject>` (take the pair from the identity provider and confirm the subject there; a copy of the `oidc_identities` table is a hint only). Have the owners told first ([Tell the owner](#tell-the-owner)).

If `CALENDAR_FEED_ENABLED` is unset, the calendar feed is off for the whole server after this start, and owners cannot create a new link. Set it to `true` if they use the feed.

This is also what an accidentally lost or recreated fence volume does, so do not reach for it for anything smaller than the situation above.

## Rotate

Contain first, then rotate, then restart once: a rotation that leaves a compromised account in place does nothing about that account, and `SECRET_KEY` rotation in particular **revokes no password, no recovery code and no OIDC link**. The order below follows what each secret lets its holder do without any owner's cooperation, most first. Make every change while the app is stopped, then start it once and read the log.

1. **`SECRET_KEY`.** The keys that seal the cookies and sign the auth and password-reset tokens are derived from it, so a leaked copy is a leak of the app's own trust anchor. Generate a new value, write it where the stack reads it (`./secrets/ovumcy_secret_key` for `SECRET_KEY_FILE`, created with `umask 077`; see [Reverse Proxy Examples](self-hosted.md#reverse-proxy-examples) for the commands), and keep the old value only as long as you need to restore a backup made under it. **If a copy of the database may have leaked too, stop there:** whoever has both can read every two-factor secret, and a rotation without the old value is what ends them. The same holds after [Contain all](#contain-all), which has already removed those secrets: leave `SECRET_KEY_PREVIOUS` unset. If only the key leaked and nothing suggests that it was used, you can keep the stored fields: set the old value in `SECRET_KEY_PREVIOUS` for this restart, run `ovumcy reencrypt-fields` at once and remove it again ([steps](self-hosted.md#rotating-the-key-without-losing-stored-fields)). While it is accepted, whoever holds it and can write to the database can still plant a value. Plan the consequences with the owners ([Secret Handling and Rotation](self-hosted.md#secret-handling-and-rotation); per-subsystem table in [cryptography](security/cryptography.md#secret_key-usage-map)):
   - every sealed cookie and session ends;
   - without the old value, every account with two-factor sign-in on is refused at its next sign-in with `two-factor unavailable`, because its secret no longer decrypts: the owner recovers through `/forgot-password` with the password and the recovery code, then turns two-factor off in Settings with the password and the new recovery code that reset showed (and on again if wanted), or you run `reset-password --full`, the only way under `OIDC_LOGIN_MODE=oidc_only`;
   - without it, stored webhook endpoints no longer decrypt either, so reminders stop until each owner re-enters theirs;
   - every armed calendar feed is disarmed and owners generate a new URL;
   - a mistyped key counts as a rotation too and disarms the feeds for good.

   The start prints `SECRET_KEY rotation detected: … calendar feed(s) disarmed`.
2. **The OIDC client secret**, when OIDC is enabled. Create a new secret at the identity provider, put it in `OIDC_CLIENT_SECRET` or the file behind `OIDC_CLIENT_SECRET_FILE`, then delete the old secret at the provider. Provider sign-ins fail between the delete and the restart, so do both inside the window. If the provider account itself may be compromised, rotating this secret is not enough: linked identities are the doors, and `reset-password --full` removes them per account.
3. **The Postgres password** (Postgres stacks only). The Postgres image reads `POSTGRES_PASSWORD` only when it initialises an empty data directory, so editing `.env` alone does not change the role's password. Change it in the database, with the app stopped and Postgres running: open `psql` as the database user (`docker compose exec postgres sh -lc 'psql -U "$POSTGRES_USER" "$POSTGRES_DB"'`) and use `\password <role>`, which asks for the new value and keeps it out of the statement text. Then set the same value in `.env` (`POSTGRES_PASSWORD`, URL-safe characters only, or whatever feeds your `DATABASE_URL` / `DATABASE_URL_FILE`) before the app starts. Also rotate it if a backup or a dump left the host.
4. **Webhook endpoints.** An owner's reminder webhook is a URL that may carry a secret of its own at the receiving service, and Ovumcy keeps it encrypted and reports only its host. After a `SECRET_KEY` rotation without the old key the stored values are unusable anyway. Where the receiver's token may have leaked, have the owner revoke it at the receiver and enter a new endpoint, or withdraw the stored one yourself (`docker compose exec ovumcy /app/ovumcy webhook set <email> --clear-url`, which also disarms the reminder). `reset-password --full` withdraws it too.

Then start (`docker compose up -d`) and check the startup lines above, `/healthz`, `/readyz`, and one sign-in. Record what you rotated and when in your own log: the server writes no line for it.

## Recover

If the data itself is damaged or may carry the attacker's changes, restore a backup from before the incident: [Docker Named Volume Restore](self-hosted.md#docker-named-volume-restore) (or the Postgres commands in [Backup and Restore Contract](self-hosted.md#backup-and-restore-contract)), then [Post-Restore Verification](self-hosted.md#post-restore-verification). A backup taken while the app ran restores only through [Restoring a backup taken online](self-hosted.md#restoring-a-backup-taken-online).

Three things a restore does not do for you:

- A restore revokes sessions, local passwords, recovery codes, webhook endpoints, second-factor enrolments and linked OIDC identities, so nothing the intruder had added before the backup point comes back. It also leaves no account a self-service sign-in: run `reset-password --full` for every account, and under `OIDC_LOGIN_MODE=oidc_only` `link-oidc-identity` with the issuer and subject confirmed with the identity provider. Do not copy them from the backup's `oidc_identities` table without that check: the table comes from the backup point, so a link the intruder had added before it would be re-created, and re-linking it hands the intruder the account again. Use the table as a hint only.
- It brings back the data as of the backup, so an erasure an owner requested after it did not happen ([Backup Restore and Erasure](gdpr.md#backup-restore-and-erasure)), and it does not undo a leaked secret: restore under a freshly rotated key, with the rotation consequences above.
- It does not return the logs. The copies from [Preserve logs](#preserve-logs) are what you keep.

## Tell the owner

Tell each owner whose account is in scope, promptly and in plain words: what you know happened and when, what data of theirs could have been read or changed, and what you did. Then what they need to do:

- sign in with the temporary password you set and choose their own;
- turn two-factor sign-in back on and regenerate the recovery code, if you removed them or rotated the key;
- generate a new calendar-feed subscribe URL, and re-enter their reminder webhook;
- re-link the identity provider, if you removed the link;
- check Settings for anything they did not set.

Do not send the temporary password, a recovery code or a subscribe URL by the channel an attacker may be reading. If you host the instance for other people, you are the controller of their data and this message is also part of your notification duty below.

## Notify

If personal data of EU or UK subjects was or may have been exposed, the 72-hour clock for the supervisory authority starts when you become aware of the breach: [GDPR Operator Guide → Breach Notification (Art. 33)](gdpr.md#breach-notification-art-33) has the test for whether it applies and the notification steps. A flaw in Ovumcy itself goes to the project through the [vulnerability reporting channel](../SECURITY.md#reporting-a-vulnerability), without the logs, the database or any owner's data attached.

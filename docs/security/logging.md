# Logging Policy

_Part of the [Ovumcy security policy](../../SECURITY.md)._

## Logging Policy

Ovumcy does **not** emit per-action audit logs by default. The `AUDIT_LOG_ENABLED` environment variable controls the audit-event stream:

- `AUDIT_LOG_ENABLED=false` (default) — the runtime emits no `security event:` lines. Everything else keeps writing: Go panics, startup configuration errors and warnings, the Fiber request log, and a small set of operational diagnostics described below.
- `AUDIT_LOG_ENABLED=true` — the runtime emits per-action security-event lines to stderr via the Go standard `log` package. Each line includes the action name, outcome, request method, **sanitized** request path (concrete date parameters are replaced with `:date` and other identifiers are similarly masked), response format, and — for authenticated requests — `user_id` and role. Example:

  ```
  security event: action="health.day_upsert" outcome="success" method="PUT"
                  path="/api/v1/days/:date" format="json" user_id="42"
                  role="owner" domain="health_data" target="day_entry"
  ```

  An action that changes health data carries the two further fields shown above: `domain="health_data"`, and a `target` naming the scope it touched (`day_entry`, `symptom`, `cycle_start`, `cycle_settings`, `tracking_settings`, `reminder_settings`, `webhook_settings`, `calendar_feed`, `timezone`, and — for the two actions that erase everything — `account_data` for a full data wipe, `account` for an account deletion; the eleven values are the distinct targets of the `healthMutationKind` declarations in `internal/api`). The target is a fixed designator chosen per action, never an identifier, an email, or submitted text, so an incident review can filter on `domain="health_data"` to select the data-changing actions, erasures included.

  One action carries a third field. `health.cycle_start_mark` adds `cycle_start_policy="unresolved"` when the implantation-caution policy could not be resolved for that mark. The request still succeeds and still answers `204`; the caution is suppressed, which is the safe direction for a prediction claim, but a suppressed caution and a caution that was never warranted are indistinguishable from outside. The field is the only signal that the check did not run. It is absent on every mark where the policy resolved, so its presence — not its value — is what an alert matches on.

  `settings.webhook_update` adds `endpoint_change` to its success line, naming what the save did to the stored endpoint: `set` (a first endpoint), `replace` (a new one over a stored one), `remove` (a withdrawal) or `unchanged` (the toggles only). Whether an endpoint was stored is read from the ciphertext's presence; the URL and its host never reach the line. The save validates the URL's shape only and does not classify the host, so an address in a metadata or link-local range saves as `set`/`replace` like any other — the delivery guard refuses it when a reminder is sent (`webhook delivery skipped: reason=…`, always on).

  The filter is a statement about the **effect** of an action, not about the sensitivity of the value submitted. Two settings therefore carry it although neither value is itself an observation: the reminder lead window (`settings.reminders_update`) decides when a cycle prediction is announced, including off-host through the webhook, and the stored timezone (`settings.timezone_update`) is the zone the request-free passes resolve "today" in, so changing it re-dates which calendar day a predicted period falls on without a single day record changing. For the same reason the filter selects onboarding: `onboarding.cycle_start_update` and `onboarding.cycle_update` write the same `users` columns the settings cycle form writes, and `onboarding.complete` seeds the first period's day records, so "were the cycle settings changed?" is answerable whichever surface the owner used.

  A mutation that changes the account record without touching the cycle record is audited under `domain="account"` instead — today that is `settings.profile_update` (`target="profile"`), the display name. It is deliberately outside `domain="health_data"`: nothing in the cycle math reads a display name, and a filter that selected it would stop meaning what it says. One account column is deliberately excluded from the stream rather than audited: `PATCH /api/v1/users/current/interface` and `POST /lang` emit no mutation event, although for a signed-in owner both persist `users.interface_language` (migration 034) — the column a fresh device is served on its next sign-in. The value is a presentation preference that neither the cycle math nor the security posture reads, so its writes are a declared exclusion, not an oversight; the theme, submitted with the same form, has no account-side half — it stays in client-side storage.

  An action that carries health data **out** of the instance is tagged the same way but under a **separate** domain, `domain="health_egress"`:

  ```
  security event: action="data.export" outcome="success" method="GET"
                  path="/api/v1/exports/csv" format="html" user_id="42"
                  role="owner" domain="health_egress" export_format="csv"
                  target="account_data"
  ```

  This is a third distinct value rather than a modifier on `health_data`, for the same reason `account` is one: each domain answers a different question, and a domain that answers two answers neither precisely. `domain="health_data"` answers *was tracked data changed or destroyed?* and keeps selecting exactly the actions it selected before this split — an erasure review must not start collecting every routine CSV download. `domain="health_egress"` answers *did any tracked data leave, from which account, and in what form?*. A review that wants both health classes at once matches the shared prefix in one clause (`domain="health_`).

  Three actions are tagged as egress today:

  | Action | `target` | Emitted when |
  | --- | --- | --- |
  | `data.export` | `account_data` | A CSV, JSON, summary or cycle-summary CSV export is served, refused, or fails. `export_format` (`csv` / `json` / `summary` / `cycles_csv`) is on **every** outcome, including a request refused before any data is read, so a rejected download is still attributable to the format that was asked for. |
  | `settings.calendar_feed_reveal` | `calendar_feed` | The one-time page shows the `.ics` subscribe URL. |
  | `auth.recovery_code_reveal` | `recovery_code` | A recovery code is displayed — on the dedicated page or in the register page's inline block; the sanitized `path` distinguishes the two. |

  Two properties hold for every egress line. The event records the **fact** of the disclosure, never the value: no subscribe URL, no feed token, and no recovery code ever reaches a log line. And the audited moment is the one where the data or the secret reaches a person — which is why the subscribe URL is audited when it is revealed and **not** on each later poll of `GET /calendar/feed/:token.ics`; the reasoning for that boundary is recorded under *Calendar-feed polling is not audited* in [Known Information Disclosure](known-disclosures.md).

  The pre-session `auth.*` events — `auth.login`, `auth.register` and `auth.recovery_start`, which run before any session exists — carry one more field when the request named a well-formed login address: `account_ref="<16 hex>"`, the first 64 bits of an HMAC-SHA256 of the normalized (lowercased) email under a key derived from `SECRET_KEY` with its own HKDF label. Denials against the same mailbox share the value and different mailboxes differ, which is what separates credential stuffing (many accounts, one source) from spraying one account; the address itself never appears. It is a pseudonym that links attempts, not an anonymiser: someone who can read the log and also send requests to the public sign-in page can try a candidate address, read the `account_ref` their own request produced, and look for it elsewhere in the log, so guarding the stream matters as much as for any other identifier. It is an identifier of the same class as `user_id` for retention purposes, and it outlives the account: deleting an account removes no line, and its references stay until the log rotates. It exists only on this audit stream (never on an always-on line below), and rotates with `SECRET_KEY`: lines written before a rotation no longer group with those after it. A request that names no parsable address, and the events of the second-factor and OIDC steps, carry none.

When enabled, these lines are visible to the operator through their container runtime (`docker compose logs`, journald, etc.) and never leave the host. They are intended for ad-hoc incident investigation — for example, to confirm whether a suspected compromise produced state-changing requests, and from which `user_id`. The audit stream is not designed as a compliance audit trail; nothing in Ovumcy itself ships, archives, or rotates these lines.

If you enable `AUDIT_LOG_ENABLED=true`, plan retention and access control around the persistent-identifier content (`user_id`, role). Treat the resulting log stream as the same sensitivity class as the database itself.

The Fiber request log (`time | status | latency | method | path | error`) is independent of `AUDIT_LOG_ENABLED` and remains enabled in all configurations. It does not include `user_id` or authenticated-session metadata. Both of its potentially sensitive columns are sanitized before they are written: the path through `SafeRequestLogPath` (the route template when it names the whole request path, otherwise the sanitized raw path — so a refusal inside mounted middleware or an unknown path logs what was requested, not the mount prefix; opaque tokens masked, control characters escaped) and the trailing error through `SafeLogError`, which masks emails, opaque tokens, recovery codes and submitted one-time codes so a handler error string cannot carry an account identifier or a credential into the log. Short secrets are matched by shape rather than by length — a recovery code and a six-digit code are both too short for the opaque-token rule — so that dates, status codes, route templates and ordinary identifiers stay readable for diagnosis.

The startup banner reflects the current setting (`audit_log=true|false`) so operators can confirm the effective configuration on each boot.

## Operational diagnostics (always on)

A handful of lines outside both streams above report that an internal operation could not complete. They are always enabled, and **ten of them name an owner by `user_id`** (seven webhook reminder lines, one egress-ledger line, one OIDC logout-state line, one field-rebind line; recounted with `git grep -n "owner id=" -- internal ':!*_test.go'`, which prints exactly those ten), so `AUDIT_LOG_ENABLED=false` does not mean "no account identifier ever reaches the log":

- the derived-cycle refresh that follows a day write, when it cannot recompute or store the owner's luteal phase (`refreshDerivedCycleSettings: luteal_phase not refreshed`) — this line names neither the owner nor the underlying error;
- the webhook reminder pass (`webhook notify: … owner id=N`), when an owner's cycle-day reminders or logs cannot be loaded, their stored endpoint cannot be decrypted, the pre-send watermark claim fails, the watermark release fails after a failed delivery, or the delivery mark cannot be written after an accepted or a failed delivery;
- the egress ledger, when it cannot load an owner's cycle-day reminders (`egress ledger: … owner id=N`);
- the OIDC logout state, when a stored `id_token_hint` does not open and its row is dropped (`oidc logout state: … owner id=N unbound=…`);
- the boot-time field rebind, once per row it converts from the legacy unbound ciphertext format (`field rebind: <column> rebound to its owner, owner id=N`), so a rebind is distinguishable from a routine boot; it prints nothing for a row already bound;
- the flash cookie, when the message that explains an error cannot be encoded or sealed (`flash cookie: encode failed: …`, `flash cookie: sealed write failed: …`) — the request still redirects, so without it an operator sees only unexplained redirects. It names no account: the reason only, through `SafeLogError`, never the payload.

One further always-on group names no `user_id` but does expose the destination **hostname** of an owner's configured webhook: the delivery skip/failure lines (`webhook delivery skipped: reason=… host=…`, `webhook delivery failed: reason=… host=…`; the unparseable-URL skip carries no `host=` — there is nothing parsed to name). The host is a fragment of the otherwise-encrypted `webhook_url`, and every line takes it from the same `parsed.Hostname()` — never the path, query or userinfo; the failure line's host-only shape is test-pinned (`TestWebhookDeliveryLogsHostOnly`).

One more always-on line names no account at all but passes a raw error: after an erasure on SQLite, when the write-ahead log cannot be truncated, Ovumcy logs `warning: sqlite wal truncate after erasure incomplete: <error>; erased pages stay in the -wal file until the next erasure or a clean stop`. The `<error>` is the SQLite driver's own text and does not pass through `SafeLogError`; it describes the checkpoint (`checkpoint failed`, `checkpoint blocked by another connection (N of M frames copied)`), not a row, and the warning is the operator's cue that the erased pages are still in the `-wal` file.

One more always-on line names neither an account nor a network: every in-process attempt-budget refusal (the sign-in account ceiling and IPv6 prefix gates, the per-client and per-account budgets of sign-in, recovery, logout, the sign-in TOTP step and settings re-authentication) prints `auth budget refused: scope=<scope> gate=<gate>`. `scope` is the budget (`login`, `recovery`, `logout`, `totp`, `totp.enroll`, `settings.reauth`) and `gate` the kind of key that was spent (`client`, `identity`, `client64`, `client56`, `client48`, `ceiling`) — never the address, prefix, email or key hash behind it. The sign-in and recovery-start account bucket does not refuse by itself: once it is spent a correct credential still goes through and everything else is answered as rate-limited, so each such attempt prints the same line with `gate=identity`, which is what shows a guess against one mailbox spread over many addresses under the ceiling. It is the only default-on signal that a `401`/`429` burst was a budget refusal rather than wrong credentials (`TestBudgetRefusalLinesNameScopeAndGateOnly`, `TestSpentAccountBudgetLogsTheIdentityGateOnSignInAndRecovery`).

None of them carries health data, an email, a full URL, or a token — the identifier (or the destination host) and the reason only, apart from the raw driver error in the WAL warning named above. The refresh line is a symptom of write contention (see *Concurrency on the SQLite baseline* in [docs/self-hosted.md](../self-hosted.md#concurrency-on-the-sqlite-baseline)); the webhook decrypt line is how a `SECRET_KEY` rotation surfaces for webhook owners, and is the signal the reminder pass's own summary does not carry.

If your deployment treats any `user_id` in a log — or the webhook destination hostname the delivery lines carry — as sensitive, plan retention and access control for the default stream too, not only for the audit stream.

## Request and boot lines (always on)

Two more lines are written whatever `AUDIT_LOG_ENABLED` says. Neither names an account, an email or a token, and both are the only default-on trace of the traffic they describe:

- `rate limit reached: method=<verb> path=<sanitized path> retry_after=<seconds>` — an edge limiter refused a request. The path goes through the same sanitizer as the request log's path column. It is the one always-on sign that a sign-in, recovery or feed endpoint was hammered past its budget; the line carries no account, so it says that a limit was reached and not whose password was guessed.
- `request rejected: 431 request header fields too large — the request head did not fit the server read buffer` — a request whose head overflowed the read buffer. Nothing is logged about the request, because nothing was parsed; the request log's own entry for it reads `404 | GET | /`, which is not a real not-found.

The start of the process writes a stable set of lines too. A start you did not cause is itself a finding (the container was restarted or recreated), and the lines below are the ones a review matches by fragment. They carry counts only:

- `Ovumcy listening on` — the startup banner: revision, timezone, registration mode, `oidc=`, `audit_log=`, the enabled limits. One per start.
- `config: SECRET_KEY supplied via` — which source the key came from (`environment`, or the `*_FILE` variable); it never prints the value.
- `calendar-feed restore fence: this database is not the one this instance last wrote` — the fence read the start as a restore or as a recreated fence volume. The line counts the feeds disarmed, the owners signed out, the webhook endpoints cleared and the local passwords revoked (a second factor and a linked OIDC identity are not revoked). This is the stable fragment to search for after a restore, and the one to treat as a finding when no restore took place.
- `calendar-feed restore fence unavailable`, `calendar-feed restore fence armed for the first time`, `calendar-feed restore fence armed:` — the fence had nowhere to keep its marker, was mounted for the first time over an existing database, or was created on a first start.
- `SECRET_KEY rotation detected` and `calendar-feed key epoch recorded for the first time` — the key changed since the previous start, or legacy feeds predating the keyed MAC were disarmed.
- `auth email repair:`, `luteal-phase recompute:` — one-shot repairs of stored data, with counts.

What to do with these when you suspect a compromise: [Incident Response](../incident-response.md).

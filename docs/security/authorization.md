# Authorization Rules

_Part of the [Ovumcy security policy](../../SECURITY.md)._

Who may call each route, whose records a call reaches, and which fields a request can set or an
answer can show. Tests compare the routes, tables and columns listed here with the running code, so a
new one has to be added here first.

## General Rules

- There is one role, `owner`. An owner has full use of their own account and none of anyone else's; an
  instance with several owners keeps them apart. No role shares an account, and no web route changes a
  role. Operator tasks run from the command line on the server, not over HTTP.
- The account comes from the session. Every read and write of a stored record is limited to that
  account. When a request names a record (a day, a symptom, a reminder, a linked identity, a sign-in),
  the server looks it up by that name **and** the session's account together.
- A record of another account and one that does not exist get the same answer. An id of zero, or one
  that is not a number where a number is expected, is refused.
- The account's own state narrows this further; see [Rules That Depend on State](#rules-that-depend-on-state).

## Routes

A `HEAD` request is answered under the same rule as the `GET` it belongs to. Static files under
`/static` are open to anyone.

### Open to Anyone

No session is needed. What guards each route is in the second column.

| Route | What it does, and what guards it |
| --- | --- |
| `GET /healthz`, `GET /readyz` | Health checks; no account data |
| `GET /favicon.ico`, `GET /robots.txt` | Fixed answers |
| `GET /privacy` | The privacy notice |
| `POST /lang` | Sets the language cookie. Stores the language on an account only for a signed-in owner |
| `GET /login`, `POST /api/v1/sessions` | Sign-in: email and password, rate-limited |
| `GET /auth/2fa`, `POST /api/v1/sessions/2fa-challenge` | Second factor: needs the sealed cookie the first one issued |
| `GET /register`, `POST /api/v1/users` | Sign-up, when `REGISTRATION_MODE` allows it |
| `GET /register/welcome` | Finishes a sign-up: one-time sealed cookie |
| `GET /recovery-code` | Shows a new recovery code once: sealed cookie |
| `GET /forgot-password`, `POST /api/v1/password-resets` | Starts a reset: email, recovery code and password |
| `GET /reset-password`, `POST /api/v1/password-resets/redeem` | Finishes a reset: sealed reset cookie |
| `GET /auth/oidc/start` | Starts a sign-in at the identity provider, from the app's own page only; anywhere else it answers with `/login` |
| `POST /auth/oidc/callback`, `GET /auth/oidc/callback` | The provider's answer: one-time sealed state cookie. The `GET` exists only with `OIDC_RESPONSE_MODE=query` |
| `GET /auth/oidc/callback/continue` | Finishes a re-authentication at the provider: one-time sealed cookie, same-site request, and the session it was started from |
| `GET /auth/oidc/logout`, `GET /auth/oidc/logout/redirect` | Sign-out at the provider: sealed one-time state tied to the session and account it was made for |
| `GET /calendar/feed/:token.ics` | The calendar feed: the secret token in the address, for that account's feed alone |

### Signed-in Owner

Each needs a live session of an account with the `owner` role, and reaches that account only.

| Area | Routes |
| --- | --- |
| Pages | `GET /`, `GET /dashboard`, `GET /calendar`, `GET /calendar/day/:date`, `GET /stats`, `GET /settings`, `GET /settings/2fa`, `GET /settings/oidc/link`, `GET /settings/calendar-feed`, `GET /onboarding` |
| Sign-out | `POST /logout`, `DELETE /api/v1/sessions/current` |
| Onboarding | `POST /api/v1/onboarding/steps/1`, `POST /api/v1/onboarding/steps/2`, `POST /api/v1/onboarding/complete` |
| Days | `GET /api/v1/days`, `GET /api/v1/days/:date`, `PUT /api/v1/days/:date`, `PATCH /api/v1/days/:date`, `DELETE /api/v1/days/:date`, `POST /api/v1/days/:date/cycle-start` |
| Symptoms | `GET /api/v1/symptoms`, `POST /api/v1/symptoms`, `PATCH /api/v1/symptoms/:id`, `DELETE /api/v1/symptoms/:id`, `POST /api/v1/symptoms/:id/restore` |
| Statistics, export, restore | `GET /api/v1/stats/overview`, `GET /api/v1/exports/summary`, `GET /api/v1/exports/csv`, `GET /api/v1/exports/json`, `GET /api/v1/exports/cycles`, `POST /api/v1/imports/json` |
| Account | `GET /api/v1/users/current`, `DELETE /api/v1/users/current`, `PATCH /api/v1/users/current/profile`, `PATCH /api/v1/users/current/interface`, `POST /api/v1/users/current/once-tips`, `PATCH /api/v1/users/current/tracking`, `PATCH /api/v1/users/current/cycle`, `PATCH /api/v1/users/current/reminders`, `POST /api/v1/users/current/timezone` |
| Webhook | `POST /api/v1/users/current/webhook`, `DELETE /api/v1/users/current/webhook`, `POST /api/v1/users/current/webhook/test` |
| Calendar feed | `POST /api/v1/users/current/calendar-feed`, `POST /api/v1/users/current/calendar-feed/rotate`, `DELETE /api/v1/users/current/calendar-feed` |
| Cycle-day reminders | `POST /api/v1/users/current/cycle-day-reminders`, `PATCH /api/v1/users/current/cycle-day-reminders/:id`, `DELETE /api/v1/users/current/cycle-day-reminders/:id` |
| Password, recovery code, second factor | `PUT /api/v1/users/current/password`, `POST /api/v1/users/current/password/step-up`, `POST /api/v1/users/current/recovery-code`, `PUT /api/v1/users/current/2fa`, `DELETE /api/v1/users/current/2fa` |
| Erasure | `POST /api/v1/users/current/data-wipe/validate`, `POST /api/v1/users/current/data-wipe`, `POST /api/v1/users/current/data-wipe/step-up`, `POST /api/v1/users/current/deletion/step-up` |
| Linked identities | `POST /api/v1/users/current/oidc/link/step-up`, `POST /api/v1/users/current/oidc/link/confirm`, `POST /api/v1/users/current/oidc/link/cancel`, `DELETE /api/v1/users/current/oidc/identities/:id` |
| Active sign-ins | `POST /api/v1/users/current/sessions/step-up`, `DELETE /api/v1/users/current/sessions/:id`, `DELETE /api/v1/users/current/sessions` |

## Rules That Depend on State

- **Onboarding not finished.** Only onboarding and sign-out are open; other pages lead there and the
  API refuses. Once it is finished, the onboarding steps change nothing.
- **Second factor required.** With `REQUIRE_TOTP=true` an account without two-factor sign-in reaches only
  its setup, the provider check for setting a local password, and sign-out until it is set up.
- **Built-in symptoms** cannot be renamed, hidden or restored. The owner's own symptoms can.
- **Hidden day fields.** Saving the day form leaves a field the owner has switched off as it was stored.
- **Sensitive actions.** Changing the password, a new recovery code, the second factor, clearing data,
  deleting the account, linking an identity and signing out other devices need a fresh proof of
  identity on top of the session: see [Password & Auth Policy](auth-policy-and-rate-limits.md) and
  [OIDC Account Linking](oidc-and-sessions.md).

## Fields

For each stored record: who can set a field, and whether an answer shows it to the account's owner. No
answer shows it to another account. **Server** means that no request can set the field to a value of its
choosing: a field of that name in a request is ignored.

### `users`

| Fields | Set by | Shown to the owner |
| --- | --- | --- |
| `email` | Owner, at sign-up only; later the operator, on the server | Yes |
| `display_name`, `timezone`, `interface_language`, `week_starts_on`, `temperature_unit` | Owner | Yes |
| `cycle_length`, `period_length`, `last_period_start`, `auto_period_fill`, `irregular_cycle`, `unpredictable_cycle`, `usage_goal`, `age_group` | Owner | Yes |
| `track_bbt`, `track_bbt_details`, `track_cervical_mucus`, `track_lh_test`, `hide_sex_chip`, `hide_cycle_factors`, `hide_notes_field`, `show_historical_phases` | Owner | Yes |
| `shown_period_tip`, `shown_dashboard_tour_tip`, `shown_sex_settings_tip`, `shown_cervical_mucus_tip` | Owner, who can only mark a tip as seen | Indirectly: a seen tip is not shown again |
| `reminder_lead_days`, `webhook_enabled`, `webhook_notify_period`, `webhook_notify_ovulation` | Owner | Yes |
| `webhook_url` | Owner | In part: the host and a masked path |
| `calendar_feed_detailed_titles`, `calendar_feed_period_span`, `calendar_feed_fertile_window` | Owner, when creating or renewing the link | Yes |
| `id`, `role`, `onboarding_completed`, `local_auth_enabled`, `must_change_password`, `totp_enabled` | Server | Yes |
| `webhook_last_delivered_at`, `webhook_last_failed_at`, `webhook_last_failure_reason`, `calendar_feed_revealed_at`, `calendar_feed_last_polled_on` | Server | Yes |
| `created_at`, `luteal_phase` | Server | Indirectly: in how far back the calendar goes and in the estimates |
| `password_hash`, `recovery_code_hash`, `auth_session_version`, `totp_last_used_step`, `recovery_code_revealed_at` | Server | No |
| `totp_secret` | Server | No. A new one is shown while the second factor is being set up, before it is stored |
| `calendar_feed_selector`, `calendar_feed_verifier_hash`, `calendar_feed_verifier_mac`, `calendar_feed_key_epoch` | Server | No. The link itself is shown once, when it is created |
| `webhook_config_version`, `webhook_period_last_sent_cycle_start`, `webhook_ovulation_last_sent_cycle_start`, `webhook_cycle_day_hold_sent_start`, `long_period_warning_cycle_start` | Server | No |

### `daily_logs`

| Fields | Set by | Shown to the owner |
| --- | --- | --- |
| `date` | Owner, as the day in the address | Yes |
| `is_period`, `flow`, `mood`, `sex_activity`, `notes`, `symptom_ids`, `cycle_factor_keys`, `pregnancy_test`, `lh_test` | Owner | Yes |
| `bbt`, `bbt_excluded`, `bbt_time_minutes`, `bbt_site`, `new_thermometer`, `cervical_mucus`, `mucus_sensation`, `mucus_appearance` | Owner | Yes |
| `cycle_start`, `is_uncertain` | Owner, by marking a cycle start or restoring an export; saving a day cannot set them | Yes |
| `id`, `user_id`, `created_at`, `updated_at` | Server | Yes |
| `auto_filled` | Server | No |

### `symptom_types`

| Fields | Set by | Shown to the owner |
| --- | --- | --- |
| `name`, `icon`, `color` | Owner, for their own symptoms | Yes |
| `id`, `user_id`, `is_builtin` | Server | Yes |
| `archived_at` | Server, at the moment the owner hides the symptom or restores a file in which it is hidden | Yes |

### `cycle_day_reminders`

| Fields | Set by | Shown to the owner |
| --- | --- | --- |
| `cycle_day`, `remind_at_hour`, `label`, `send_label` | Owner | Yes |
| `id`, `user_id` | Server | Yes |
| `last_sent_on`, `created_at` | Server | No |

### `oidc_identities`

| Fields | Set by | Shown to the owner |
| --- | --- | --- |
| `id`, `user_id`, `issuer`, `created_at` | Server | Yes |
| `subject` | Server, from the identity provider's answer | No. The page that confirms a new link shows it, before it is stored |
| `last_used_at` | Server | No |

### `auth_sessions`

| Fields | Set by | Shown to the owner |
| --- | --- | --- |
| `remembered` | Owner, when signing in | Yes |
| `sid_hash`, `user_id`, `created_at`, `last_seen_at` | Server | Yes |
| `session_version`, `expires_at`, `revoked_at` | Server | No |

### Internal Tables

No request sets a field of these and no answer shows one: `app_state`, `oidc_logout_states`,
`operator_actions`, `register_pickup_tokens`, and `schema_migrations`, the list of applied database
migrations, which only the migration runner writes.

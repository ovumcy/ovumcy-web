### Security

- **The webhook save audit line says what happened to the endpoint.** With `AUDIT_LOG_ENABLED=true`, `settings.webhook_update` carries `endpoint_change="set|replace|remove|unchanged"`, so repointing the endpoint is distinguishable from a toggle change. The URL and host are never logged.

- **OIDC callback refusals name their cause on the audit line.** With `AUDIT_LOG_ENABLED=true`, `auth.oidc_callback` now carries `cause=` `state_missing`, `state_mismatch`, `provider_error`, `code_missing`, `exchange`, `provider_unreachable`, `expired`, `nonce` or `audience` besides the existing ones; the page still shows one generic failure. An ID token whose own `iss` mentions the key fetch can no longer hide `issuer_mismatch`, and an unreachable key endpoint now reads `provider_unreachable`.

- **A refused sign-in budget now leaves an always-on log line.** Every in-process attempt-budget refusal (account ceiling, IPv6 prefix gates, TOTP, recovery, re-auth) logs `auth budget refused: scope=<scope> gate=<gate>` with no address, email or key value, so stuffing and spraying no longer look like ordinary `401`s.
- **Pre-session audit events can be grouped by account.** With `AUDIT_LOG_ENABLED=true`, `auth.login`, `auth.register` and `auth.recovery_start` carry `account_ref`, a truncated HMAC of the login email under a `SECRET_KEY`-derived key. It never reaches an always-on line, never holds the address, and changes when `SECRET_KEY` rotates.

### Security

- **A refused sign-in budget now leaves an always-on log line.** Every in-process attempt-budget refusal (account ceiling, IPv6 prefix gates, TOTP, recovery, re-auth) logs `auth budget refused: scope=<scope> gate=<gate>` with no address, email or key value, so stuffing and spraying no longer look like ordinary `401`s.
- **Pre-session audit events can be grouped by account.** With `AUDIT_LOG_ENABLED=true`, `auth.login`, `auth.register` and `auth.recovery_start` carry `account_ref`, a truncated HMAC of the login email under a `SECRET_KEY`-derived key. It never reaches an always-on line, never holds the address, and changes when `SECRET_KEY` rotates.

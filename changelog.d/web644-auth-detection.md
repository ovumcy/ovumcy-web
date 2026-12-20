### Security

- **A refused sign-in budget now leaves an always-on log line.** Every in-process attempt-budget refusal (account ceiling, IPv6 prefix gates, TOTP, recovery, re-auth) logs `auth budget refused: scope=<scope> gate=<gate>` with no address, email or key value, so stuffing and spraying no longer look like ordinary `401`s.

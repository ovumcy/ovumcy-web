### Fixed

- **`link-oidc-identity` says why a link could not be written.** Any failure of the write was reported
  as "already linked to a different account". Only an identity another account really holds gets that
  answer now; a database that refused the write is reported with its own reason. In the settings the
  same failure now reads as the service being unavailable, and the confirmation stays valid for
  another try.
- **An account that could not be created leaves the cause in the log.** The person still sees the
  general answer; the operator finds one `account creation failed:` line, without an email.
- The operator journal names no account that is gone, also when its owner deleted it while a command
  was waiting for the operator.

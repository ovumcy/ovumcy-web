### Added

- **The default log says when somebody signed in, exported data or changed an account.** With
  `AUDIT_LOG_ENABLED` off, sign-ins and their refusals, password recovery and reset, changes to the
  password, two-factor sign-in, provider link, feed link and webhook address, exports, restores and
  erasures now leave one short `account event:` line each. It holds the action, the outcome and a
  reason, and never an account id, an email or a network address. With `AUDIT_LOG_ENABLED=true` the
  log is as before. If you parse or alert on the default log, expect the new lines.

### Fixed

- **A request refused for its size is logged with the answer it got.** A body past the limit, or a large
  restore while too many are under way, was written to the request log as a `404`. It now leaves one
  line, `request rejected before routing:`, with the real status, the method and the path.
- With provider sign-out on, a sign-out that could not go on to the provider now leaves a line in the
  log. Before, nothing showed that the session at the provider could still be open.

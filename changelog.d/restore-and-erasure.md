### Changed

- **The audit log records each read of the list of days.** With `AUDIT_LOG_ENABLED=true`, `GET /api/v1/days` leaves one line
  with `action="data.days_read"` and `domain="health_egress"`, as an export does. It names the account, and no date or note.
  A log filter that counts `health_egress` lines will count these too.

### Fixed

- **A restored backup no longer keeps the sign-out records of a sign-in provider.** The start that detects a restore already
  ends every session. It now also deletes the records kept for signing those sessions out at the provider, and the startup
  line counts them.
- **On SQLite, an erasure no longer waits without a limit for its turn to clean up the write-ahead log.** With every
  database connection busy, the cleanup gives up after 4 seconds. The erasure is complete by then, and the log has the same
  warning as for any cleanup that did not finish. A cleanup that has started still runs to its end.

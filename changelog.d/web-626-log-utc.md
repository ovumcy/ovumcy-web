### Changed

- **Log timestamps name their instant.** The request log, the security-event lines and the database logger now start every line with an RFC 3339 timestamp in UTC (`2026-12-15T18:04:05Z`) instead of a local date or bare time of day. A log parser keyed on the old layout needs updating (WEB-626).

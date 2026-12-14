### Fixed

- **Reminders are no longer skipped on a spring-forward day.** When the configured reminder hour does not exist on a DST day (e.g. 02:00 in America/New_York on 2026-03-08), a server started in the hour before the jump now sends that day's reminders on startup instead of waiting for the next day.

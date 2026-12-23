### Changed

- **The embedded SQLite engine is 3.54.1** (from 3.53.2). Nothing to do: the database file format and
  the settings Ovumcy opens it with are unchanged. **Go modules:** `modernc.org/sqlite` 1.64.0 with the
  `modernc.org/libc` 1.80.1 it is built against, `modernc.org/memory` 1.12.1, `glebarez/go-sqlite`
  1.23.0, `dustin/go-humanize` 1.1.0. This closes the five modules that were past the 90 days
  `SECURITY.md` allows; none had a known vulnerability.

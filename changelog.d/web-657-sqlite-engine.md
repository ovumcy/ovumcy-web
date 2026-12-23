### Security

- **The embedded SQLite engine is 3.54.1** (from 3.53.2). SQLite 3.54.0 fixes ten published
  vulnerabilities (CVE-2026-119371 to CVE-2026-119379 and CVE-2026-119591), three of them rated high.
  Ovumcy could not be attacked through any of them: they need SQL text written by the attacker, a
  crafted database file, or the FTS, R-Tree and session extensions, which it does not use. Nothing to
  do: the database file format and the settings Ovumcy opens it with are unchanged.

### Changed

- **Go modules under the SQLite engine:** `modernc.org/sqlite` 1.64.0 with the `modernc.org/libc`
  1.80.1 it is built against, `modernc.org/memory` 1.12.1, `glebarez/go-sqlite` 1.23.0,
  `dustin/go-humanize` 1.1.0. This closes the five modules that were past the 90 days `SECURITY.md`
  allows.

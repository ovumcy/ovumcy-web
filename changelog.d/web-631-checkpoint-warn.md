### Changed

- **A WAL cut that does not complete after an erasure is logged.** On SQLite, every erasure ends with a `wal_checkpoint(TRUNCATE)` that removes the erased pages from the `-wal` file. When another connection holds it past the 5-second busy timeout, or the checkpoint fails, the server now logs a warning line (no owner data: frame counts or the database error). Until the next erasure or a clean stop, a copy of the volume still holds the erased pages (WEB-631).

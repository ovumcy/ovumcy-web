### Documentation
- **What a deletion does not reach is now written down.** The data-handling guide and the backup contract state that a backup keeps erased records until it rotates out, that a SQLite file written before v2.0.0 may still hold rows deleted under it (and how to clear them once with `VACUUM`), and what Postgres, snapshots and logs keep after an erasure.

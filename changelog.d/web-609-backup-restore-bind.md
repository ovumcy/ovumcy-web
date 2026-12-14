### Fixed

- **Backup examples can no longer overwrite the backup being restored.** The self-hosted SQLite and PostgreSQL backup and restore examples name every archive and dump by timestamp, write to `*.tmp` and rename only after a content check, and take the rollback backup under a name of its own before any volume or schema is removed.
- **Post-restore verification says when a restore revokes.** Calendar feeds are disarmed and passwords revoked only when the startup log reports a restore; a restored database whose fence marker matches the fence file starts as an ordinary restart.
- **The prebuilt-binary example binds to localhost.** The README example sets `LISTEN_ADDRESS=127.0.0.1` and says what an unset value exposes: every IPv4 interface, open registration and `COOKIE_SECURE=false`.

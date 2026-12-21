### Changed

- **The compose files cap each container's log.** Every service in `docker-compose.yml` and in the `docs/examples` stacks now sets the `json-file` log driver with `max-size: "10m"` and `max-file: "5"`, so a busy or attacked instance cannot fill the disk through its log, and the newest 50 MB stay readable with `docker compose logs`. A host whose Docker daemon sends logs elsewhere (journald, a log shipper) should drop the `logging:` block from each service after updating. The block is checked by the compose hardening test.
- **`.env.example` advises turning `AUDIT_LOG_ENABLED` on ahead of time** instead of "only when investigating": security-event lines are not recorded retroactively.

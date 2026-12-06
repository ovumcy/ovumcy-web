### Added

- **Prebuilt Linux binaries on every release.** Each GitHub Release now carries static `amd64` and `arm64` binaries with a `SHA256SUMS` file and a build provenance attestation, so a non-Docker install needs neither Go nor Node.js (#1465). README › Prebuilt binary covers verification and the required settings.

### Fixed

- **The source-build instructions name the restore fence.** README › From source now sets `CALENDAR_FEED_FENCE_PATH`, without which the server refuses to start.

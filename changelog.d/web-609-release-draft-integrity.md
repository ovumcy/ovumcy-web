### Fixed

- **Release binaries: a refilled draft never pairs an old `SHA256SUMS` with new archives, and a prerelease tag makes a prerelease.** Re-running the binary release deletes the draft's previous checksum list before replacing the archives, so a failed upload leaves the draft without `SHA256SUMS` rather than with a mismatched one. A tag with a suffix (`v2.6.0-rc.1`) now creates a prerelease draft, and a reused draft whose prerelease flag disagrees with its tag is refused.

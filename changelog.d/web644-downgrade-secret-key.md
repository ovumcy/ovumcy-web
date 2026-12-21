### Fixed

- **The way back to v2.5.0 names where v2.5.0 reads its key.** `docs/self-hosted.md → Downgrading from v3.0.0 to v2.5.0` step 5: the v2.5.0 compose file mounts no secret file and reads `SECRET_KEY` from `.env` only, so an instance that moved its key to `./secrets/ovumcy_secret_key` puts the same key back into `.env` (or re-enables the file mount) before starting v2.5.0; without it v2.5.0 refuses to start.

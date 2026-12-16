### Fixed

- **The upgrade and verification docs no longer lead an operator astray.** When moving an existing stack's secret into `./secrets/ovumcy_secret_key`, the self-hosted guide now says to put the current `SECRET_KEY` in the file, not a newly generated key, which would replace the instance key once `SECRET_KEY` leaves `.env`. The README's prebuilt-binary check adds `gh release verify-asset`, so a renamed archive from an older release no longer passes. The README no longer tells you to take a release's digest pin from that release's own files, which cannot carry it.

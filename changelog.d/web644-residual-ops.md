### Changed

- **The `docker run` example keeps the key in a file.** It generates `secrets/ovumcy_secret_key` with mode 600, mounts it read-only through `SECRET_KEY_FILE`, and drops all capabilities with `no-new-privileges`; the guide now describes what Docker Desktop does with a missing key file and why its key-file permission warning appears whatever a compose `mode:` says.
- **Both nginx examples log the calendar-feed URL without its token.** A `log_format` masks `/calendar/feed/<token>.ics` in the access log.
- **The README names the two reset paths that skip the TOTP step**, with a link to the known disclosures.
- **The root-compose smoke test also breaks the key file.** A missing, empty or directory key file must leave the app unhealthy and stopped.
- **Dependabot waits before offering a release.** Minor updates are held 5 days, patch updates 3 and other ecosystems 5; security updates are not delayed.

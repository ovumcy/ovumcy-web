### Security

- **A changed or cleared display name no longer lingers in the SQLite write-ahead log.** The log is cut after the update, as it already is for erased notes and reminder labels.
- **The luteal-phase refresh warning no longer names the owner or prints the driver error.**
- **Boot warns when `SECRET_KEY` and `SECRET_KEY_FILE` hold different keys.** `SECRET_KEY` still wins; the warning says so and that removing it switches keys, ending sessions and making TOTP secrets and webhook URLs unreadable. It never prints a key, part of one, or a digest.
- **The reminder label is no longer described as private.** The hint, in every language, now says the label is stored unencrypted on the server and goes to your webhook only if you tick the include box.

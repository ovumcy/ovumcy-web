### Security

- **`SECRET_KEY` can be rotated without losing stored fields.** Encrypted two-factor secrets, webhook
  addresses and provider-logout hints now name the key that sealed them. To rotate, set the new key in
  `SECRET_KEY` and the old one in `SECRET_KEY_PREVIOUS` or `SECRET_KEY_PREVIOUS_FILE`, restart, run
  `ovumcy reencrypt-fields`, then remove the old key. Sessions, sealed cookies and calendar feed links
  still end at a rotation. **A release without key ids cannot open values written by this one: back up
  the database before the upgrade.** Keep the old key as long as you keep backups made before the run.

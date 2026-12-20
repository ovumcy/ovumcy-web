### Security

- **Post-registration sign-in respects a second factor.** If an account turns on two-factor authentication before its post-registration sign-in link is used, the link no longer signs it in; the account signs in at the login page with its second factor.
- **Sign-out state cannot outlive an erased account.** Saving an account's single-sign-on sign-out state now checks, under a row lock, that the account still exists, so a sign-in racing an account deletion can no longer leave that state behind.
- **Warning for a byte-order mark in secret files.** When `SECRET_KEY_FILE` (or another `*_FILE` secret) starts with a UTF-8 byte-order mark, the server logs a warning at startup. The mark stays part of the value, so existing instances keep their key; saving the file without it changes the key.

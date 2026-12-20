### Security

- **Post-registration sign-in cannot outlive a credential change.** The post-registration sign-in link is now tied to the account's session version at the moment it was issued. If the account changes its password, signs out everywhere, clears its data or turns on two-factor authentication before the link is used, the link no longer signs it in; the account signs in at the login page.
- **Sign-out state cannot outlive an erased account.** Saving an account's single-sign-on sign-out state now checks, under a row lock, that the account still exists, so a sign-in racing an account deletion can no longer leave that state behind.
- **Warning for a byte-order mark in secret files.** When `SECRET_KEY_FILE` (or another `*_FILE` secret) starts with a UTF-8 or UTF-16 byte-order mark, the server logs a warning at startup. The mark stays part of the value, so existing instances keep their key; saving the file without it changes the key.

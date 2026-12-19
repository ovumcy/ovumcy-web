### Fixed

- **The nginx feed-token mask matches only the feed path.** The pattern is anchored to the start of the URI, so a request such as `/login?/calendar/feed/` is logged under its real path instead of the masked feed path. The examples note that nginx's error log still quotes the raw request line.
- **The key-generation snippets keep an existing key.** Re-running them no longer replaces `secrets/ovumcy_secret_key`, which would end every session and leave stored TOTP secrets unreadable.

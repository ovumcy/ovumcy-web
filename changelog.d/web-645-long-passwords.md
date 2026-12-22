### Changed

- **Passwords can have up to 128 characters in any alphabet.** The limit used to be 72 bytes, which is 36 Cyrillic letters or 18 emoji; a longer password is now accepted instead of refused with `password too long`, and all of it counts. Existing passwords keep working and nothing has to be changed. A password longer than 72 bytes is stored in a form v3.0.x cannot check; see [Downgrade Caveats](https://github.com/ovumcy/ovumcy-web/blob/main/docs/self-hosted.md#downgrade-caveats).

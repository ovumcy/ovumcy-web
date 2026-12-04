### Security

- **Every pre-prefix sealed cookie is expired after an upgrade.** Under `COOKIE_SECURE` a browser still holding the unprefixed copy of a flash, handoff, TOTP or OIDC flow cookie from before the cookie prefixes now has it expired on its next request at its own path, as the old session and CSRF cookies already were, instead of carrying it until it lapsed.

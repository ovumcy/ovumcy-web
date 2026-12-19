none

The start-time rebinder no longer treats users.webhook_url as a column that may hold an unbound value: no release wrote it unbound, so such a value is refused instead of opened and rewritten. Documentation and the upgrade fixture are corrected to match; no operator-visible behaviour changes for any database a release produced.

### Fixed

- **Operator documentation matches v3.0.0.** The self-hosting guide gains an `Upgrading to 3.0.0` section, and its upgrade steps name the secret file the compose files now mount. Corrected: how to turn off two-factor sign-in after a key change (the new recovery code is needed), the Postgres step of the v3.0.0 downgrade, which operator commands need the restore fence, restoring a copy taken before v2.0.0, moving a volume into a proxy stack, and the log-rotation limits the compose files set. The existing-Traefik example now keeps `/readyz` off the public edge.
- **Notes about releases before v3.0.0 moved** out of the self-hosting guide into `docs/upgrade-history.md`: the known issues of 2.0.0, the older upgrade notes, and the downgrade entries for migrations up to `052`.
- **Security, privacy, export and prediction documents corrected against the code**, among them the second factor before a forced reset, the contents of security-log lines, the stored webhook and feed columns, the export and restore field rules, and the calendar's ovulation marker.
- **The issue template's vulnerability link** opens GitHub private reporting instead of a general mailbox.

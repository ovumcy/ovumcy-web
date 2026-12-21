### Internal

- **Publish re-reads a moving alias before refusing.** The publish run's public check re-reads `:main` (or `:latest`) up to five times, 50 s in all, when GHCR still serves the previous digest right after the promotion moved it; a release or `sha-` tag is still read once. A correct publish no longer fails on registry read-after-write lag that a re-run could not recover.

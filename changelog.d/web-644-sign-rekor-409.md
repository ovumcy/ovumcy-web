### Fixed

- **Image signing survives a transparency-log conflict.** When cosign's own retry hits Rekor's "equivalent entry already exists" (409), the publish job checks whether the digest already carries a signature that verifies against this workflow's identity and, if not, signs again with a fresh key; any other signing error still fails, and promotion still verifies the signature first.

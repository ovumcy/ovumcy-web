### Changed

- **Image verification commands now prove which release and commit an image came from.** The `cosign verify` and `gh attestation verify` commands in README.md and SECURITY.md pin the tag's own workflow run and the commit the tag names, and check the digest the tag resolves to. The previous forms bound the image to this repository only, so they also accepted an image signed for an older release or for `main`; re-run the new commands against the image you run.

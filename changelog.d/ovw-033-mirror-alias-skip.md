### Security

- **The Docker Hub mirror no longer rewrites a tag that already names the signed digest.** A re-run of a release reads each Docker Hub alias first and skips the copy only when the tag already resolves to the digest the run signed; an absent tag, a failed or rate-limited read, or another digest still copies. A re-run therefore works the same whether or not Docker Hub tag immutability is enabled for the version and `sha-` tags. SECURITY.md now states that tags are not a trust anchor on either registry (GHCR has no tag immutability): pin by digest and verify it.

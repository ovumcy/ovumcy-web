### Fixed

- **SBOM attestations and the Docker Hub mirror's signature survive a transparency-log conflict.** The same Rekor 409 handling the image signature got now covers the per-platform SBOM attestation (accepted only if an attestation pinned to this run's identity, ref and commit is already on the digest, else attested again) and the Docker Hub mirror's signature (signed again, and the kept bundle is still verified before anything is pushed). At most three attempts; any other error still fails the run.

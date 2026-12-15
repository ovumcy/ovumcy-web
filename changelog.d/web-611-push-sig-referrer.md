### Fixed
- **Docker Hub images are published again.** The publish job now uploads the Docker Hub copy's signature itself and reads it back by its own digest, instead of waiting on Docker Hub's referrers listing; an image whose signature Docker Hub does not hold is still never tagged there. The signer, issuer and `cosign verify` command are unchanged.

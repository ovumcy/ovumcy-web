### Security

- **A release tag now waits for a person's approval before anything is published.** The tag run's new `approve-release` job runs in the `release-approval` environment, which requires the maintainer's review; it holds no token scope and reads no secret. The image publish and the release binaries run only over that job's success on a tag, so nothing is pushed to a registry, signed or attached to a release before the approval. The rolling `:main` publish does not wait. The release procedure is written down in `docs/security/release-runbook.md`.

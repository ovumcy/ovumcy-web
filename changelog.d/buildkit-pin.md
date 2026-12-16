### Changed

- **The image publish and the rebuild check now run one pinned BuildKit.** Both use `moby/buildkit:v0.35.2` by digest instead of whatever `buildx-stable-1` names on the day, so a rebuild compares two builds rather than two builder versions. The publish logs in to Docker Hub before it sets up the builder, so the BuildKit pull is authenticated there; the rebuild check pulls it with a bounded retry.

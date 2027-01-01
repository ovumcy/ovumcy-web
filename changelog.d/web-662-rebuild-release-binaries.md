### Internal

- **A release that stopped half way can still get its binaries.** When a release run failed after its image tag was written, for example because Docker Hub refused the copy, the archives and the draft release of that version could not be made any more. `release-binaries.yml` can now be started at the tag itself. It first verifies the published image on both registries against the tag and its commit, and it writes no image and no tag.

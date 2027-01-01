### Internal

- **A breaking change can no longer be released under a minor version.** 3.1.0 shipped two entries marked `Breaking (API shape)` although such changes belong to a major release. Assembling a release now refuses a version that does not raise the major number while one of its entries is marked `Breaking`, and the changelog check refuses such a section in `CHANGELOG.md` for every release after 3.1.0.

### Added

- **The container image and the release archives carry the licenses of the code inside them.** Until now an archive held only Ovumcy's own `LICENSE`, and the image held none. Both now ship `LICENSE`, `THIRD_PARTY_LICENSES.md` and the new `THIRD_PARTY_LICENSE_TEXTS.txt`, the license files of every Go module compiled into the binary, so they can be read without a network. In the image they are in `/usr/share/licenses/ovumcy/`.

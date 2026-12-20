### Fixed

- **Weak-key warning catches any repeated block.** A `SECRET_KEY` made of one block repeated, at any length (16 bytes twice, 17 x 2, 20 x 2, a block three times plus a partial tail), now draws the boot warning; a 32-byte key of two identical 16-byte halves is no longer exempt. It is still only a warning, and the key is never printed. The end-to-end harness's fallback key no longer repeats.

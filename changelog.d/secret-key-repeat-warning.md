### Fixed

- **Weak-key warning covers a repeated block.** A 64-character `SECRET_KEY` made of one short block repeated (16 x 4, 32 x 2) now draws the same boot warning as other low-entropy keys. It is still only a warning, and the key is never printed.

### Fixed

- **Weak-key warning covers a repeated block.** A `SECRET_KEY` longer than 32 characters made of one block repeated (16 x 3, 24 x 2, 16 x 4, 32 x 2) now draws the same boot warning as other low-entropy keys. It is still only a warning, and the key is never printed.

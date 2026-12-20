### Fixed

- **`ovumcy --help` prints usage instead of starting the server.** `--help` and `-h` print the command list and exit without reading the configuration or opening the database.
- **The startup field rebind names each owner it touches.** Every row converted from the legacy ciphertext format logs `owner id=N`, so a rebind can be told apart from a routine boot.

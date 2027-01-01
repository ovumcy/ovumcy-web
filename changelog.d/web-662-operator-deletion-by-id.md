### Fixed

- **`ovumcy users delete` erases the account it showed, or nothing.** The command asked about one account and then looked the typed address up again. It now erases the very account it put before you. If that account got another address or role, or is gone, by the time you answer, the command says so and deletes nothing; look at `ovumcy users list` before you run it again.

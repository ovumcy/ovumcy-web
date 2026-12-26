### Fixed

- **A long history no longer keeps other people from saving.** On SQLite, many saves at once in an account with years of daily entries were served one after another before anyone else got a turn, and another account could wait for most of a minute or get an error. Saves of all accounts now take turns, so another account waits for about one save.

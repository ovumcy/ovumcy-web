### Fixed

- **A long history no longer keeps other people waiting.** On SQLite, many saves at once in an account with
  years of daily entries were all served before anyone else got a turn, and another account waited for up to
  a minute to save. All writes now take turns, so others wait for about one save.

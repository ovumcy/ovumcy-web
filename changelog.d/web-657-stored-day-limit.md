### Security

- **One account can no longer fill the server's memory with a long history.** An account now stores at most
  20 000 days, about 54 years of daily entries. A new day or a restore past that is refused with a message,
  and an account that already has more keeps, edits, deletes and exports everything it holds. Pages no longer
  load the text of every note, one account's pages read its history one at a time, and at most four accounts
  do so together.

### Changed

- **A long JSON or CSV export is sent while it is read.** The file is the same, but a download over about
  256 KB no longer states its size in advance, and one that fails midway ends as a failed download. A second
  export of the same account waits for the first. `GET /api/v1/days` works the same way for a range of more
  than 31 stored days.

### Changed

- **A server that runs without its restore marker keeps the calendar feed off until you turn it on.** This concerns only
  servers with `CALENDAR_FEED_FENCE_OPTOUT=true` whose marker file is missing or cannot be written. Such a start cannot
  tell an old backup from the current database, so it no longer turns the feed on because the server used it before 3.1.
  Set `CALENDAR_FEED_ENABLED=true` to have the feed on.
- **While the marker file cannot be written, every such start clears the feed links, also with
  `CALENDAR_FEED_ENABLED=true`.** Until now the links stayed. Owners can create new ones once the file can be written.

### Fixed

- **A marker file that cannot be written for a while ends nobody's sign-in.** With `CALENDAR_FEED_FENCE_OPTOUT=true`, turning
  the feed off on such a start made the next start sign every owner out and remove every password. Now such a start only
  clears the feed links.

### Changed

- **A server that runs without its restore marker keeps the calendar feed off until you turn it on.** This concerns only
  servers with `CALENDAR_FEED_FENCE_OPTOUT=true` whose marker file is missing or cannot be written, and only where the feed
  was on because the server used it before 3.1. Such a start cannot tell an old backup from the current database, so it no
  longer turns the feed on by itself. Set `CALENDAR_FEED_ENABLED=true` to keep the feed.

### Fixed

- **A marker file that cannot be written for a while ends nobody's sign-in.** With `CALENDAR_FEED_FENCE_OPTOUT=true`, turning
  the feed off on such a start made the next start sign every owner out and remove every password. Now such a start only
  clears the feed links, and owners create new ones.

### Security

- **The calendar feed is off on a new server.** A subscribe link carries its secret in the URL, so
  the operator now turns the feed on with `CALENDAR_FEED_ENABLED=true`, and the server prints a
  warning on every start while it is on. A server where an account already has a feed link keeps the
  feed after the upgrade and prints the same warning; set the variable to `true` or `false` to
  choose. After a start with `false`, or one that reads a restored backup, only `true` turns the
  feed on again. An existing server with no feed link starts with the feed off.
- **Breaking (API shape): `POST /api/v1/users/current/calendar-feed` and `…/rotate` answer `409`
  with `calendar feed switched off` while the feed is off.** Revoking a stored link still works.

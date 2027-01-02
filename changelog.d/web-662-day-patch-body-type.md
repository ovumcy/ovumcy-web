### Changed

- **Breaking (API shape): a partial day write whose body names no day field is refused instead of being
  called saved.** `PATCH /api/v1/days/{date}` with JSON sent without `Content-Type: application/json`, which
  is what `curl -d` does by default, answered `200` although nothing of the body was applied. It is now
  `415 unsupported_media_type`, as for `PUT`, and nothing is written. If a script of yours gets this answer,
  add the header. Writes with the header, forms that name a day field and the forms of the web pages work as
  before.

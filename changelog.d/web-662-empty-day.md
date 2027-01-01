### Changed

- **Breaking (API shape): a day write whose body holds no day is refused instead of emptying the day.**
  `PUT /api/v1/days/{date}` replaces the whole day. JSON sent without `Content-Type: application/json`, which is what `curl -d`
  does by default, was read as a form without a single field: the stored day was replaced by an empty
  one and the answer was `200`. It is now `415 unsupported_media_type`, and nothing is stored. If a
  script of yours gets this answer, add the header. Writes with the header, the forms of the web pages
  and `PATCH` work as before.

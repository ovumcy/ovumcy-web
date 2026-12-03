### Changed

- **OpenAPI cookie names.** `docs/openapi.yaml` now states that every cookie it names is a base name, sent as `__Host-` plus that name under `COOKIE_SECURE=true`, so a client generated from the spec knows to prefix it.

### Fixed

- **An unsupported `DEFAULT_LANGUAGE` refuses the boot.** A value such as `xx` used to start the server with an empty default catalogue, so a request naming no language got an empty medical disclaimer in `/api/v1/stats/overview` and raw keys on the pages. The server and `ovumcy notify` now stop before opening the database with an error that lists the supported codes. An empty value still means `en`, and a regional tag such as `de-AT` still resolves to its base language.

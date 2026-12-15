### Internal

- **Fuzz targets for the untrusted-input parsers.** Native `go test` fuzz targets now cover JSON import decoding and planning, sealed-cookie opening, session and password-reset token parsing, redirect and current-path sanitizing, `PUBLIC_BASE_URL`, the request timezone and the BBT measurement time. The ordinary test lane runs each over its seed corpus; `go test -fuzz=<Name>` explores further.

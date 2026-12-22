### Fixed

- **Exports name their encoding.** The CSV and JSON downloads now say `charset=utf-8` in their
  `Content-Type`, so a program that opens them need not guess and names in other alphabets stay readable.

### Internal

- **Every page, API read and static file is now checked for its headers.** A test reads each of them over
  an HTTPS setup, along with the common refusals, and checks the HTTPS-only header, the content security
  policy, a content type that matches the body, and secure cookie names. Another sends `TRACE` requests
  and checks that they are refused and nothing is echoed back.

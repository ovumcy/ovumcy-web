### Fixed

- **A missing `/static` path now answers with the security headers.** A request for an absent asset or a directory under `/static` rendered the not-found page without `Content-Security-Policy`, `X-Frame-Options`, `Referrer-Policy` and the other default headers, because the embedded file server reset the response first. It now carries the full set and `Cache-Control: no-store`.
- **The OIDC hand-off page no longer passes its URL on as a `Referer`.** In `OIDC_RESPONSE_MODE=query` that URL carries the authorization code; the interstitial now sends `Referrer-Policy: no-referrer`, so the next request does not repeat the code into proxy logs.

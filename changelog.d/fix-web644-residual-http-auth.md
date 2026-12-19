### Security
- **The Origin/Referer check now also runs over plain HTTP.** A state-changing request with `Origin: null`, or with no `Origin` and a `Referer` from another site, is refused over HTTP as it already was behind TLS. A request with neither header is still decided by the CSRF token, which stays required.
- **Error pages written before routing carry HSTS too.** With HSTS enabled, a refusal such as an oversized request now sends the `Strict-Transport-Security` header like every other response.

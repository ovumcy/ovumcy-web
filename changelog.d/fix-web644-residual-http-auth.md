### Security
- **The Origin/Referer check now also runs over plain HTTP.** A state-changing request with `Origin: null`, or with no `Origin` and a `Referer` from another site, is refused over HTTP as it already was behind TLS. A request with neither header is still decided by the CSRF token, which stays required.

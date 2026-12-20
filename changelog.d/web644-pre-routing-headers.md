### Security

- **The two answers fiber writes before routing carry the security headers.** A request with an unknown method (for example `PROPFIND`) is answered `501`, and one naming more than 16 trailers `431`, before any middleware runs; both went out without HSTS, the Content-Security-Policy, `nosniff` and `Cache-Control: no-store`. They now carry the same set as every other response.

### Changed

- **Every response now asks search engines to stay out.** The server sends `X-Robots-Tag: noindex, nofollow` on all answers (previously `noindex` on the not-found page and the `.ics` feed only), and serves `/robots.txt` disallowing every path.
- **Responses now carry `Cross-Origin-Resource-Policy: same-origin`.** Another site can no longer load the instance's pages, API answers or assets as a subresource. A proxy or page that embeds the instance's assets from a different origin would need its own exception.
- **Versioned static assets are now cached for a year.** A `/static` request carrying the running release's own `?v=` token is answered `Cache-Control: public, max-age=31536000, immutable`, so browsers stop revalidating CSS and JS every hour. Only a commit-revision token qualifies; `dev`, `-dirty`, a hand-set `BUILD_REVISION` and any other token keep `max-age=3600`.
- **The Caddy example stacks no longer announce the proxy.** Both Caddyfiles drop the `Via: 1.1 Caddy` and `Server: Caddy` headers. The self-hosting guide now covers what the public edge reveals: Certificate Transparency logs make the hostname public (a wildcard certificate hides it), and how to publish your own `security.txt`.

### Fixed

- **Paths that only start with `/static` now answer with `Cache-Control: no-store`.** A request such as `/staticfoo` is not an asset, but the cache exemption matched the spelling, so its not-found page went out without `no-store`. The exemption now covers `/static` and `/static/…` only.

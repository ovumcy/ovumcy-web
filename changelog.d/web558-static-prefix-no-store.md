### Fixed

- **Paths that only start with `/static` now answer with `Cache-Control: no-store`.** A request such as `/staticfoo` is not an asset, but the cache exemption matched the spelling, so its not-found page went out without `no-store`. The exemption now covers `/static` and `/static/…` only.

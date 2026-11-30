### Changed
- **The main client script ships minified.** `web/static/js/app.js` is now built with esbuild
  (about 327 KB → 122 KB, 77 KB → 31 KB gzipped); behaviour and the Content-Security-Policy are
  unchanged. esbuild is a pinned build-time dev dependency only and adds no code to the bundle.

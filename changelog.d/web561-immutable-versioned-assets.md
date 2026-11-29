### Changed

- **Versioned static assets are now cached for a year.** A `/static` request carrying the running release's own `?v=` token is answered `Cache-Control: public, max-age=31536000, immutable`, so browsers stop revalidating CSS and JS every hour. Builds without a clean revision (`dev`, `-dirty`) and any other token keep `public, max-age=3600`.

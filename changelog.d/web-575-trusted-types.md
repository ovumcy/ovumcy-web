### Security
- **Trusted Types are enforced.** The Content-Security-Policy adds `require-trusted-types-for 'script';
  trusted-types ovumcy-htmx ovumcy`: the browser refuses an HTML or script string at a DOM sink unless one
  of the app's two named policies produced it. htmx parses its answers through `ovumcy-htmx`, which refuses
  scripts; the app reads server answers through `ovumcy` only into inert documents. There is no default
  policy. A reverse proxy must pass the app's CSP through unchanged: dropping either directive removes the
  protection, and a second CSP header of its own with another `trusted-types` list stops every page update.

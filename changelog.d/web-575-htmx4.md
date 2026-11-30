### Dependencies

- **htmx 4.** The vendored `htmx.min.js` moves from htmx.org 2.0.11 to 4.0.2, bundled with its
  `htmx-2-compat` extension (implicit attribute inheritance; 4xx/5xx answers stay unswapped). The
  app's listeners use the htmx 4 event names and request context. A DELETE still sends its fields
  in the request body, never in the URL, and htmx's JavaScript evaluation stays disabled. No
  change in behaviour is intended.

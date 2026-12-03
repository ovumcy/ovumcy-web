### Security
- **htmx's guards no longer wait for the app script.** The settings and request guards htmx needs
  (a DELETE keeps its fields, the account password among them, in the request body; script
  evaluation stays refused) now ship inside `htmx.min.js`. A slow or failed `app.js` could
  otherwise let the delete-account and 2FA-disable forms send their fields in the URL.

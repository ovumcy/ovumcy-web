### Security

- **The CSRF token in each page is now masked afresh on every render.** A compressed response no longer repeats the same secret bytes from one request to the next, which closes the BREACH-style length oracle on the token. Forms, htmx requests and the `X-CSRF-Token` header keep working unchanged; a client that sends the raw cookie value is still accepted.

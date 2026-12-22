### Security

- **The calendar feed link no longer takes its host from the request.** Without `PUBLIC_BASE_URL`
  the server used to build the link from the `Host` header, or from the forwarded host behind a
  trusted proxy. It now sends the path alone and the page fills in the address open in the browser;
  with JavaScript off, the page asks you to put your server's address in front. Links already in a
  calendar app keep working.

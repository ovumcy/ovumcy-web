### Security

- **Breaking: with `COOKIE_SECURE=true`, session and CSRF cookies carry the `__Host-`/`__Secure-` prefix.** The auth
  cookie is now `__Host-ovumcy_auth`, the CSRF cookie `__Host-ovumcy_csrf`, and every other sealed cookie
  takes `__Host-` (or `__Secure-` for the OIDC callback, step-up and logout-bridge cookies, which live on a
  narrower path). Browsers refuse a `__Host-` cookie set by another subdomain, so an application on a
  sibling subdomain can no longer plant a session or a known CSRF token for the instance. **Upgrading signs
  every browser out once:** the old `ovumcy_auth` is no longer read, and the server expires it and the old
  `ovumcy_csrf` on the next request. Instances with `COOKIE_SECURE=false` keep the unprefixed names and are
  not signed out. An API client that sends the session cookie by name must use the prefixed name on a
  `COOKIE_SECURE` instance.

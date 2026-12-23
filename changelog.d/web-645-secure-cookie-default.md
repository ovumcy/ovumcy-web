### Security

- **Breaking (configuration): `COOKIE_SECURE` is on when it is unset.** Browsers then keep the sign-in
  cookies only on an `https://` address. **A server opened over plain `http://` with the variable
  unset cannot sign anyone in after the upgrade: set `COOKIE_SECURE=false` before the first start.**
  With an `http://` `PUBLIC_BASE_URL` such a server refuses to start and names both settings. An HTTPS
  server with the variable unset signs every browser out once. Servers that already set `true` or
  `false` are not affected. The unset default does not send `Strict-Transport-Security`;
  `COOKIE_SECURE=true` does. See
  [Upgrading to 3.1.0](https://github.com/ovumcy/ovumcy-web/blob/main/docs/self-hosted.md#upgrading-to-310).

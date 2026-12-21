# Auth Cookie Scoping — Design Note (SEC-L9, WEB-573)

_Part of the [Ovumcy security policy](../../SECURITY.md)._

This note states what the code does with the auth cookie's name, `Domain` and `Secure` attributes, and what
that implies. SEC-L9 described the gap as a design note; WEB-573 closed it for `COOKIE_SECURE` deployments.

## What the code does today

- One resolver names every sealed cookie and the CSRF cookie on the wire: `cookieWireName` in
  `internal/api/cookie_wire_name.go`. Under `COOKIE_SECURE` a cookie at `Path=/` takes the `__Host-` prefix
  (`__Host-ovumcy_auth`, `__Host-ovumcy_csrf`) and a cookie on a narrower path takes `__Secure-` (the OIDC
  callback, step-up hand-off and logout-bridge cookies). With `COOKIE_SECURE` off the name is the base name
  (`ovumcy_auth`), since a prefixed cookie is stored only with `Secure` from a secure origin.
- The write, the clear and the read all go through that resolver (`handler.cookieName(spec)` in
  `sealed_cookie_transport.go`, `handler.requestSealedCookie` for reads). The AEAD AAD stays bound to the
  base name, so the prefix changes where a value travels, never what it opens to.
- `sealedCookieSpec` has no `Domain` field, so no cookie carries a `Domain` attribute; `Secure` is
  `handler.cookieSecure || spec.forceSecure`.
- The read side resolves the name with fasthttp's first-match scan over the `Cookie:` header
  (`RequestHeader.Cookie` → `peekArgStr`). With a prefixed name that scan can only meet cookies the browser
  accepted under the prefix rules.
- The plaintext preference cookies `ovumcy_lang` and `ovumcy_tz` are `Path=/` and take `__Host-` under
  `COOKIE_SECURE` as well (WEB-582), through `handler.preferenceCookieName`. The page scripts write
  `ovumcy_tz` too, so `base.html` hands them the wire name in `<meta name="ovumcy-timezone-cookie">`; the
  scheme alone cannot tell them, since TLS may end at a proxy. Their unprefixed copies are expired the same way.
- On upgrade, a browser still holds the pre-prefix `ovumcy_auth` and `ovumcy_csrf`. The server no longer reads
  them, and `RetirePrePrefixCookies` expires them on the browser's next request under `COOKIE_SECURE` (never on
  the calendar feed, an embedded static file, `/healthz` or `/readyz`, which set no cookie). The cost is one forced sign-in per browser.
  The pre-prefix copies of every other sealed cookie (flash, handoffs, TOTP, OIDC flow cookies) are never read
  either; the same sweep expires each at its own path and `SameSite` (`retiredSealedCookieSpecs`).

## What that implies

**Under `COOKIE_SECURE`, a sibling subdomain cannot plant the session or the CSRF token.** The browser refuses
a `__Host-` cookie unless it is `Secure`, `Path=/` and has no `Domain`, so only this exact host can have set it.
Another application on the same registrable domain (`Domain=example.com`) can still set an unprefixed
`ovumcy_auth`, but nothing reads that name. That closes the two cookie-tossing outcomes: signing the victim
into an attacker's own account with a validly sealed session, and fixing a CSRF token the attacker knows.

**With `COOKIE_SECURE=false` the SEC-L9 gap remains, by necessity.** The names stay unprefixed, so a sibling
subdomain, or an on-path attacker over plain HTTP, can plant a same-named cookie, and the first-match read lets
the browser's cookie-jar order decide which one is honoured. A sealed value cannot be forged without
`SECRET_KEY`, but an attacker's own valid session can be planted. Plain HTTP is a local or trusted-network
posture; OIDC already refuses to start without `COOKIE_SECURE`.

## Summary

| Posture | Name on the wire | Planted same-name cookie |
| --- | --- | --- |
| `COOKIE_SECURE=true` | `__Host-ovumcy_auth`, `__Host-ovumcy_csrf`, `__Host-ovumcy_lang`, `__Host-ovumcy_tz`; `__Secure-` on narrow paths | `__Host-`: refused by the browser; the unprefixed name is not read and is expired on sight. `__Secure-` (OIDC narrow-path cookies): possible from a sibling on HTTPS, but refused on read — the payload's binder hash must match the browser's `__Host-ovumcy_oidc_binder` |
| `COOKIE_SECURE=false` | `ovumcy_auth`, `ovumcy_csrf`, `ovumcy_lang`, `ovumcy_tz` | Possible from a sibling subdomain or plain-HTTP path; first match wins |

Switching `COOKIE_SECURE` from true to false leaves the browser's `__Host-` copies unread and unexpired until
they lapse: the session and CSRF cookies on their own TTLs, `__Host-ovumcy_tz` with the browser session, and
`__Host-ovumcy_lang` after up to a year. Sign-out in the plain posture retracts only the unprefixed names.

Tests: the `COOKIE_SECURE` cookie-prefix row of the Test Enforcement Matrix in [SECURITY.md](../../SECURITY.md).

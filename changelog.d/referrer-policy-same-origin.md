### Changed

- **`Referrer-Policy` is now `same-origin`** (was `strict-origin-when-cross-origin`). Every response the server sends carries the new value, so self-hosted instances without a proxy overriding it see the change: links to other sites no longer receive a `Referer` naming the instance. Not `no-referrer`, which makes browsers send forms with `Origin: null` and breaks CSRF validation (docs/SECURITY_INVARIANTS.md).

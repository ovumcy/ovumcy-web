### Breaking Changes

- **API clients (`/api/v1/*`, changed in place; `docs/openapi.yaml` `info.version` is now `3.0.0`).** Each change has its own **Breaking (API shape)** entry below.
  - `DELETE /api/v1/users/current/2fa` requires `code` (an authenticator code or the recovery code, which is then spent); the password alone gets `401 totp invalid code`.
  - `POST /api/v1/users/current/recovery-code` requires `code` while two-factor sign-in is on (`401 totp invalid code`).
  - `PUT /api/v1/users/current/2fa` no longer replaces an enrolled authenticator: `409 totp already enabled`; turn 2FA off first.
  - `POST /api/v1/users/current/password/step-up` requires `code` while two-factor sign-in is on (`401 totp invalid code`).
  - `POST /api/v1/users` answers `403 registration disabled` once an account exists, because an unset `REGISTRATION_MODE` now means `first-owner`.
  - Every request except `POST /api/v1/imports/json` with a valid session is refused with `413 request_too_large` past 256 KiB, on the wire and after decompression (it was 16 MiB).
  - `POST /api/v1/imports/json` refuses a file naming more than 200 new custom symptoms with `400 import file names too many new symptoms`; it used to restore the file with those names dropped.
  - Registration, password reset, password change and local-password setup refuse a common password with `400 password too common`.
  - `POST /api/v1/sessions` answers `403 two-factor unavailable` for an account whose TOTP secret no longer decrypts (it used to send it to a forced reset); the OIDC callback redirects to `/login` with the same message, and the `totp_unverifiable` reset cause is gone.
  - A forced reset reached through SSO on an account with two-factor sign-in passes the 2FA challenge first; `POST /api/v1/sessions/2fa-challenge` then answers `403 password change required` (a browser is sent to `/reset-password`) instead of a session.
  - An operator-forced reset reached by password sign-in on an account with two-factor sign-in now passes the 2FA challenge first: `POST /api/v1/sessions` answers `200 {"requires_totp": true}` (a browser is sent to `/auth/2fa`) instead of `403 password change required`, and `POST /api/v1/sessions/2fa-challenge` then answers `403 password change required` with the reset cookie. A forced-reset token minted by v2.5.0 for such an account is refused after the upgrade (`400 invalid reset token`); the owner signs in again.
  - An operator-forced reset of an account with two-factor sign-in keeps its recovery code and shows no recovery-code page, unless the 2FA challenge was answered with the recovery code: then the reset shows a new one.
- **Operators.**
  - Sign-up closes after the first account unless `REGISTRATION_MODE=open` is set; `OIDC_AUTO_PROVISION=true` refuses to start without it, and so does `ovumcy link-oidc-identity`.
  - SSO accepts only an ID token issued to Ovumcy alone (`aud` and `azp`); a provider that adds audiences needs a dedicated client, and ZITADEL needs `OIDC_ALLOWED_EXTRA_AUDIENCES`.
  - An unsupported `DEFAULT_LANGUAGE` refuses the start.
  - The first start rebinds field-encrypted values and records migration checksums; back up the database and its `SECRET_KEY` first. v2.5.0 refuses the upgraded database: going back means restoring that backup and following `docs/self-hosted.md → Downgrading from v3.0.0 to v2.5.0`.
  - A backup restore also deletes every OIDC identity link and clears every TOTP enrollment; each owner needs `ovumcy reset-password --full`.
  - The example stacks read the secret from `./secrets/ovumcy_secret_key`; SQLite files become `0600`; `/healthz` and `/readyz` are rate-limited per client and the proxy examples no longer expose `/readyz`.

### Changed

- **The self-hosting guide has a verified way back to v2.5.0.** `docs/self-hosted.md → Downgrading from v3.0.0 to v2.5.0`: isolate external access, restore the pre-upgrade backup, run `ovumcy reset-password --full` for every account (v2.5.0's restore keeps OIDC links and TOTP enrollments), re-link under `oidc_only`, and check the links before reopening. Downgrade Caveats cover migrations `053` and `054`. The API contract documents `403 registration disabled` on sign-up and the `400` for too many new custom symptoms on restore. The README's configuration notes are corrected, and its upgrade notes shrink to one short "Upgrading to v3.0.0" box; the notes for v2.0.0 and v2.1.0 move to `docs/self-hosted.md → Historical upgrade notes`.

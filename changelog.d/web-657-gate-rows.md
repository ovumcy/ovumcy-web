### Changed

- **The upgrade guide says more about this release.** "Upgrading to 3.1.0" now also
  explains the sign-out after a time without use, provider tiles, the calendar feed switch and the
  stricter restore, and "Downgrade Caveats" covers longer recovery codes and stored fields that name
  their key.
- **Four deliberate limits are written down** in `docs/security/known-disclosures.md`: a password with
  a space at either end also signs in without it, a page left open keeps its content when the session
  ends by itself, the provider sign-in cookies carry the `__Secure-` prefix, and a request from
  another site can use up a one-time value on four pages if it carries no `Sec-Fetch-*` headers.

### Security

- **Library updates have a time frame.** A new version without a known vulnerability is adopted within 90
  days (`SECURITY.md`, Dependency Updates); fixes keep their shorter targets.
- **The nginx examples overwrite `X-Forwarded-Host`.** A visitor could set the host name shown on their
  own sign-in and privacy pages. If you copied an nginx example, add
  `proxy_set_header X-Forwarded-Host $host;`.

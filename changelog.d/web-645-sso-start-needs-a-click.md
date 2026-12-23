### Security

- **SSO sign-in starts only from the button on the sign-in page.** A link on another site, a bookmark or
  an application tile at your provider that points to `/auth/oidc/start` now opens the sign-in page, and
  nothing begins until you click. Before, such a link could sign you in without a click, or restart a
  sign-in in progress.

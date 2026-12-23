### Security

- **A "back" link can no longer start an SSO sign-in.** A crafted link to the privacy page, or a language
  switch sent from another site, could make the page's "back" link point to `/auth/oidc/start`, so a click
  on it began a sign-in at your provider without saying so. Such an address is now replaced by the usual
  one.

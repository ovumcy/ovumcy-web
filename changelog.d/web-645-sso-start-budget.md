### Security

- **Another page can no longer use up your SSO sign-in attempts with embeds.** Images, frames and
  background requests pointing at the provider sign-in routes are turned away before they are counted,
  and links from other sites that start a sign-in have a budget of their own. A page that repeatedly
  loads the provider's return address as a full page can still use your attempts up; see Known
  Disclosures.

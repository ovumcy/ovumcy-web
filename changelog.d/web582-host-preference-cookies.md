### Security

- **Breaking: with `COOKIE_SECURE=true`, the language and timezone cookies carry the `__Host-` prefix too.** They are
  now `__Host-ovumcy_lang` and `__Host-ovumcy_tz`. An application on a sibling subdomain could set an
  `ovumcy_tz` for the whole domain and so move the day the dashboard saves to and the dates onboarding
  records; the server no longer reads the unprefixed names, and expires a browser's old copies on its next
  request. The page writes the timezone again on its next load; a language saved in Settings is re-issued
  from the account at the next sign-in, which the `__Host-ovumcy_auth` rename already forces once.
  Instances with `COOKIE_SECURE=false` keep the unprefixed names.

### Security

- **A form value in the page address no longer overrides the form.** Settings, onboarding, the language
  switch and the cycle-start confirmation read their fields from the form body only. A value under the
  same name in the URL used to win over the one that was submitted, and could supply a field the form
  had left out. The documented API sends these fields in the body, so a client that follows it needs no
  change; one that put them in the query string has to move them. Exports read their range from the
  query string only, as documented.

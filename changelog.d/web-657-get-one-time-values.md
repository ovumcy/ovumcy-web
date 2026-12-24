### Changed

- **One more deliberate limit is written down** in `docs/security/known-disclosures.md`: a request from
  another site can use up a one-time value on four pages if it carries no `Sec-Fetch-*` headers, for
  example on a plain-HTTP address.

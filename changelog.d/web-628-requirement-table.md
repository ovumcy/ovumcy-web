### Changed

- **Every OWASP ASVS 5.0 level 1 and 2 requirement is listed with its result and evidence** in
  `docs/security/evidence/RELEASE_REQUIREMENTS.json`. Reading them again corrected the count for v3.1.0: 175 of 195
  applicable requirements are met, not 175 of 192. Two that counted as met depend on how the server is run: sending HSTS
  (V3.4.1) and which addresses the proxy redirects to HTTPS (V4.1.2, not met by the example proxies). Three that counted as
  not applicable do apply: two are met (V5.2.3, V7.2.3) and one depends on how the server is run (V12.3.4). The application
  did not change.

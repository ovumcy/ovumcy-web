### Changed

- **Every OWASP ASVS 5.0 level 1 and 2 requirement is listed with its result and evidence** in
  `docs/security/evidence/RELEASE_REQUIREMENTS.json`. Reading them again corrected the count for v3.1.0: 174 of 195
  applicable requirements are met, not 175 of 192. Two that counted as met depend on how the server is run: sending HSTS
  (V3.4.1) and which addresses the proxy redirects to HTTPS (V4.1.2, not met by the example proxies). The inventory of
  cryptography missed one line (V11.1.2). Three that counted as not applicable do apply: two are met (V5.2.3, V7.2.3) and
  one depends on how the server is run (V12.3.4). The application did not change.
- **The open findings are counted again.** Up to now one medium finding was given as open, which was too low. v3.1.0 has no
  critical or high one, 10 medium, 111 low and 33 informational. The security audit history says what is counted.

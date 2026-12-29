### Changed

- **Every OWASP ASVS 5.0 level 1 and 2 requirement is listed with its result and evidence** in
  `docs/security/evidence/RELEASE_REQUIREMENTS.json`. Reading them again corrected the count for v3.1.0: 173 of the 192
  applicable requirements are met, not 175. The other two depend on how the server is run: sending HSTS (V3.4.1) and
  which addresses the proxy redirects to HTTPS (V4.1.2, not met by the example proxies). The application did not change.

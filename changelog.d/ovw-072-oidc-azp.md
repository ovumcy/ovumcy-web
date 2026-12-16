### Security

- **SSO sign-in checks the ID token's `azp`.** A token whose `azp` names another client is now refused, and so is a token issued to several audiences with no `azp`. Before, any token whose audience merely contained this client passed. Providers that issue single-audience tokens are unaffected (OVW-072, WEB-626).

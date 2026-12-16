### Security

- **SSO sign-in accepts only an ID token issued to Ovumcy alone.** A token whose `aud` lists any other client or API is now refused, even when its `azp` names Ovumcy, because the other audience could replay it here. **Operator action:** if your identity provider adds audiences to the ID token (an audience mapper, a client shared between apps, an attached API), register a dedicated client for Ovumcy before upgrading; otherwise SSO sign-in fails with the generic error and the audit line carries `cause="foreign_audience"` (OVW-072, WEB-630).

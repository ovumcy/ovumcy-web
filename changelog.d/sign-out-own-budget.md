### Fixed

- **Signing out at the provider no longer depends on the sign-in limit.** With `OIDC_LOGOUT_MODE=provider` or `auto`, the step that ends the provider's session shared the per-address limit of single sign-on attempts, so after many attempts from one address it could be refused while the Ovumcy session had already ended. It is no longer counted there. Nothing to set.

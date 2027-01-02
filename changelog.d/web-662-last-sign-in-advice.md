### Fixed

- **Breaking (API shape): unlinking your only sign-in identity no longer tells you to set a password you
  already have.** On a server with `OIDC_LOGIN_MODE=oidc_only` the last linked identity cannot be unlinked,
  whatever password the account holds, and the refusal advised setting a local one first. It now says that
  this identity is the only way to sign in and that another has to be linked first. The refusal of
  `DELETE /api/v1/users/current/oidc/identities/{id}` keeps its status `403`; its error key is
  `last sign-in method` instead of `local password required`. A script that reads the key has to expect the
  new one.

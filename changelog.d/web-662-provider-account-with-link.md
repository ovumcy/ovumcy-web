### Fixed

- **A first sign-in through a provider that fails half-way can be repeated.** With
  `OIDC_AUTO_PROVISION=true`, the new account and its link to the provider are now stored together or
  not at all. Before, an error between the two left an account without its link, and every later
  sign-in of that person was refused. Such an account from an earlier version is not changed; link
  it with `ovumcy link-oidc-identity`.

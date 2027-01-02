### Changed

- **An upgrade removes provider links whose account no longer exists.** This concerns only SQLite
  servers with provider sign-in (OIDC). The start removes such leftover links once and changes nothing
  else. Whoever signs in with that provider identity afterwards is treated as a new person. A removed
  link comes back only from a backup taken before the upgrade, and is removed again at the next start.

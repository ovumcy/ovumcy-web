### Changed

- **Signing out one device also renews your own sign-in.** You stay signed in, but the session key in
  your browser is replaced, as it already was after the other actions that ask for your password. A copy
  of the old one stops working. If the new session cannot be stored, no device is signed out.
  Of two sign-outs sent from two tabs at the same moment, only the first goes through. The other signs
  nothing out and asks you to try again, and the browser stays signed in.
- **The audit stream says whose account a second-factor or provider sign-in was for.** `auth.2fa` and
  `auth.oidc_callback` lines carry the same `account_ref` as password sign-ins, also when they are refused.
  Where no account is known, and on `auth.oidc_start`, it reads `unknown`. It is never an address or a name.

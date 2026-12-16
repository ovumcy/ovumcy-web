### Security

- **Breaking (API shape): turning two-factor sign-in off now needs a code as well as the password.** `DELETE /api/v1/users/current/2fa` requires `code`: a current authenticator code or the account's recovery code. A recovery code used here is spent, and Settings points to creating a new one. Codes count against the same attempt budget as the sign-in 2FA step. An owner who has lost the authenticator and has no unused recovery code needs the operator's `ovumcy reset-password --full`. API clients that send only the password now get `401 totp invalid code`.

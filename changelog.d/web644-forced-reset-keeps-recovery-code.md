### Security

- **An operator-forced password reset no longer issues a new recovery code to an account with two-factor on, unless its two-factor check used the code up.** The fresh code a forced reset used to show let whoever completed it turn two-factor off. For such an account the reset now sets the new password and signs you in, keeps your existing recovery code valid and unchanged, and shows no recovery-code page; two-factor can still be turned off only with your authenticator or that code. Accounts without two-factor, and resets started from a spent recovery code, behave as before.

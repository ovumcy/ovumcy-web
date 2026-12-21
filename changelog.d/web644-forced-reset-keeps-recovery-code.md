### Security

- **An operator-forced password reset no longer issues a new recovery code to an account with two-factor on.** A forced reset is completed with the password alone, so the fresh code it used to show let whoever held the password turn two-factor off. For such an account the reset now sets the new password and signs you in, keeps your existing recovery code valid and unchanged, and shows no recovery-code page; two-factor can still be turned off only with your authenticator or that code. Accounts without two-factor, and resets started from a spent recovery code, behave as before.

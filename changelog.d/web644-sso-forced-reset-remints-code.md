### Security

- **An operator-forced reset reached through SSO issues a new recovery code when its two-factor check spent the old one.** Signing in through SSO into a forced password change asks for the second factor first; answering it with the recovery code uses that code up. The reset now shows a new code at the end in that case, so you are not left without one. A forced reset reached with the password alone still issues no code to an account with two-factor on.

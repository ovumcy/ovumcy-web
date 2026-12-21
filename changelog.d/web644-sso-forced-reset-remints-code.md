### Security

- **An operator-forced reset reached through SSO issues a new recovery code when the account has none left.** Signing in through SSO into a forced password change asks for the second factor first; answering it with the recovery code uses that code up. When the account holds no code at that point, the reset now shows a new one at the end, so you are not left without one. A forced reset reached with the password alone still issues no code to an account with two-factor on. With the audit log on, spending the code at that SSO check is logged as `recovery_code_consumed`.

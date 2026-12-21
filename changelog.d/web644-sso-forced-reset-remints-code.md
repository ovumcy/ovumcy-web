### Security

- **An operator-forced reset issues a new recovery code when its two-factor check used the code up.** Signing in into a forced password change asks for the second factor first; answering it with the recovery code uses that code up, and the reset then shows a new one at the end, so you are not left without one. Answered with the authenticator, the reset issues no code. With the audit log on, spending the code at that check is logged as `recovery_code_consumed`.

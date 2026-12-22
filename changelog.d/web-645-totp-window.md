### Security

- A two-factor code is accepted for the current 30-second step and the one before it, no longer for the next one. An authenticator whose clock runs ahead of the server's is refused for the first seconds of each code; set both clocks, or set `TOTP_ACCEPT_NEXT_CODE=true`, which warns on every start.
- `REQUIRE_TOTP=true` (off by default) holds an account without two-factor sign-in at its setup page until it is set up; API calls get `403 two-factor setup required`. An unusable value of either setting refuses the start.
- A two-factor setup page that a later visit replaced says so (`409 totp setup replaced`), and its codes no longer count as wrong attempts.

### Security

- A link followed from another web page no longer replaces the key of a two-factor setup in progress. The setup page then says that setup is already open and offers to start again.
- Requests refused under `REQUIRE_TOTP=true` are recorded in the security event stream as `access.two_factor_setup`.

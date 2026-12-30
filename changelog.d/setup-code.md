### Changed

- **Breaking (API shape): the first account of a server needs a setup code.** While `REGISTRATION_MODE` is unset
  (`first-owner`) and the server holds no account, the sign-up page and `POST /api/v1/users` also ask for a code, sent
  as `setup_code`. Without the right one they answer `400 setup code invalid`. The new command `ovumcy setup-code`
  prints it on the server (`docker compose exec ovumcy /app/ovumcy setup-code`), so only somebody who runs the server
  can open its first account. The code has 28 characters and comes from `SECRET_KEY`: nothing is stored,
  and a restart keeps it.
  - A server that has an account notices nothing. A server without one, a freshly installed or an emptied one, needs
    the code after the upgrade.
  - `open` and `closed` work as before, and so does `ovumcy users create`.
  - A script that signs up the first account sends `setup_code`, or uses `ovumcy users create` instead.

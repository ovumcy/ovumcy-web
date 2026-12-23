### Security

- **A webhook endpoint can no longer hold up everyone else's reminders.** An endpoint that answered with
  `101 Switching Protocols` and then went silent kept the delivery waiting past its 10-second limit, for as
  long as it liked. Reminders are sent by one pass over all accounts, so the accounts after it got none
  until the server was restarted. Such an answer now ends the delivery at once as not accepted, and every
  connection carries the 10-second limit itself.

### Changed

- **Reminders to a slow address no longer delay the others.** The pass sends to up to eight accounts at a
  time instead of one, so an address that takes its full 10 seconds holds one place, not the whole pass.

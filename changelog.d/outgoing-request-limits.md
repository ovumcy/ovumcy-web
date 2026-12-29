### Fixed

- **A slow reminder address no longer holds a reminder pass for minutes.** Once one account's address has taken a minute in total, the rest of that account's reminders wait for the next pass, with a log line and a new `left for the next pass (slow address)` line in the `ovumcy notify` report. An address that answers at an ordinary pace still gets everything in one pass.
- **A database that does not answer no longer holds the reminder scheduler.** Every query of a reminder pass now ends after 30 seconds at the latest.
- **A stop waits up to 7 seconds for a running reminder pass, instead of 5.** A reminder that the stop cuts off is given back to the next pass even when the database is busy.

### Security

- **Reminders are never sent to `fd00:ec2::23`**, the address where AWS EKS gives a pod its credentials, whatever `WEBHOOK_BLOCK_PRIVATE_ADDRESSES` says.
- **A sign-in provider that answers `101 Switching Protocols` is refused at once.** Such an answer has no end that a time limit could reach.

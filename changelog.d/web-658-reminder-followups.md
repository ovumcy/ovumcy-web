### Fixed

- **A cycle-day reminder sent as JSON without `remind_at_hour` is refused.** The answer is
  `400`; before, the reminder was saved for midnight.
- **The audit log records an undelivered webhook test message as a failure.** The
  `settings.webhook_test` line now says `outcome="failure"` with a fixed `reason`; before, it said
  `success` whether or not the endpoint took the message.

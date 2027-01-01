### Fixed

- A reminder lead time of 0 days now shows the dashboard reminder only on the day itself, as the setting says. The dashboard treated 0 as the default of 3 days; webhook reminders already followed the setting.
- The reminder card in Settings now counts cycle-day reminders. With both reminder types unticked and a cycle-day reminder stored, it said that nothing becomes due while that reminder was being sent. When the cycle-day reminders cannot be loaded, the card says so instead of guessing.
- On a server that sends reminders with the `notify` command on a schedule, the card now shows the last accepted delivery instead of saying that none is recorded. It also no longer says so about a stored address it cannot open.

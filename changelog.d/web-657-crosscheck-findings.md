### Security

- **`ovumcy repair symptom-names` no longer prints a symptom name when it fails.** An error on reading a
  group named the symptom, and one on an unreadable day printed what the day stored. They now give the
  account, the group's position or the day's number. The report itself still lists the names to merge.

### Fixed

- **A PostgreSQL server that stops answering no longer holds the reminder pass after a send.** Giving back an
  unsent reminder and recording the outcome of a delivery now end after 6 seconds; before, they had no limit.

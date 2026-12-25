### Fixed

- **On SQLite, saves made at the same moment no longer stall.** Marking a new period day with auto-fill on,
  answering the cycle-start question or marking a cycle start could hold up every other request until a
  timeout when several of them ran at once.

### Fixed

- **A start on PostgreSQL no longer waits for a locked database without end.** When another process
  keeps a lock that the schema check or a migration needs, the start and every `ovumcy` command that
  opens the database now give up after two minutes, as they did on SQLite. The error says what to look
  for, and nothing of the unfinished migration is kept. A migration that is running is never cut off.

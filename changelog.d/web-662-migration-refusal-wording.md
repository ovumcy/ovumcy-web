### Fixed

- **A refused start no longer claims that the database is unchanged when it cannot know.** When a migration is
  refused, migrations that the same start had already applied stay, and a start of an older version may have
  filled in checksums in the list of applied migrations. The messages now say exactly that. What is refused, and
  what to do about it, is as before.

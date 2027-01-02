### Changed

- **Saving a day is faster on a long diary.** Each save read the whole history four times, three of them while it held
  the database's write lock. On a day without a period it now reads it twice, so the save ends sooner and another save
  waits less. What a save does, and when it is refused, stays the same.

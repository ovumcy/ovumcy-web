### Fixed

- **Closing a page no longer overwrites a change made elsewhere.** When a day was still being saved as you
  closed its page, the last save went out without saying what the page had shown in the fields being saved.
  A note, a symptom, an excluded temperature or a cycle start added meanwhile on another device could be
  lost. The last save is now checked like any other and is refused when something else changed the same
  thing; your own earlier save does not count as such a change. If the server restarts between the two
  saves, the last one can be refused, never let through unchecked.
- **A save that fails at the last moment no longer takes an earlier one with it.** The earlier save of the
  page could be refused as replaced although the later one was not stored, and both were lost.
- **Many saves of one account no longer hold up everyone else's on SQLite.** They now wait for each other
  outside the database.

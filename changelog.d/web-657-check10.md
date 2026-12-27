### Fixed

- **"Keep mine" no longer takes off a symptom ticked elsewhere.** If a symptom or a cycle factor was ticked in
  another tab or on another device while a day was open, and you had changed another one in the same list, "keep
  mine" removed the first. It now stays unless you un-ticked it yourself. v3.0.1 did the same.
- **A symptom archived or renamed elsewhere is no longer dropped or switched** when a refused day save is settled.
  A tick of an archived one stays, also when another symptom of the same save was renamed. A tick of a renamed one
  is taken back, and the message says that nothing was saved: look at the new name and tick it again, unless it was
  archived as well.
- **A late answer to an older save no longer blocks clearing the day.** On a slow connection, when the answer to a
  save sent with Enter came after that of a newer one, "Clear today" was refused until the page was reloaded.

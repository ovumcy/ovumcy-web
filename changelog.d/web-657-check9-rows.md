### Fixed

- **Correcting the period start no longer removes a day restored meanwhile.** A Settings page opened before a backup was restored could delete the restored day, with its cycle start, when the start was corrected on it. The change is now refused, and the page asks to be reloaded.
- **Deleting a day names the hidden data on it.** The question lists the kinds of data that Settings hides, such as notes, never the values. A delete whose question did not name them, or named another number of neighbouring days, is refused.
- **The temperature field says when hidden details go with it.** Clearing a temperature deletes its measurement time, site and thermometer mark. When Settings hides these details, a line under the field now says that they exist.
- **A renamed symptom is not saved under its old name.** Ticking a symptom on a page opened before it was renamed is refused. The page then shows the new name, and typed text stays.
- **A failed write on SQLite no longer blocks the ones after it.** When the database refused to finish a write, for example on a full disk, later writes could fail until a restart.

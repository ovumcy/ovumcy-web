### Fixed

- **A day page no longer says "Saved" for a cycle start it did not write.** If the cycle starts changed after the
  page asked whether a new cycle begins, answering yes is now refused as a whole: nothing is written, the page
  says so and leaves the question open again. A script that sends neither `base_` fields nor `shown_day` is handled
  as before.
- **Un-ticking a period day clears only the days that its own tick filled.** It could also clear days that ticking
  another day had filled, and days entered by hand in an old version. The question before the un-tick names exactly
  the days that go. Which tick filled a day is recorded from this release on, so days filled before the upgrade stay
  and are un-ticked one by one.
- **A field turned off in Settings while a page save is running** is no longer written with "Saved"; the page is
  told to reload. A page opened without the field does not clear it once it is turned on again, whichever
  button settles a refused save.
- **An outdated Settings page no longer hides or shows a symptom that was renamed since.** It is told that the
  symptom changed, and shows its current name.
- **An outdated page no longer puts an older time zone back** when another device has stored a newer one.

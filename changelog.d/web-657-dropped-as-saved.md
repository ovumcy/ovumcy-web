### Fixed

- **An older page no longer reports "saved" for something it did not store.** If the period or the temperature
  of a day was removed on another device, picking a flow, a cycle-start answer, a temperature detail or the
  exclusion on the page that still shows it is now refused, and nothing is written. A script that sends neither
  `base_` fields nor `shown_day` is handled as before.
- **A field turned off in Settings meanwhile is no longer dropped as "saved".** A page opened before notes,
  temperature, cervical mucus, ovulation tests, intimacy or cycle factors were turned off is now told that
  nothing was saved and to reload, when it sends something other than what the day already holds.

### Fixed

- **A page left open no longer removes or rewrites a day that changed since.** Deleting a day, the dashboard's
  "Clear" and "Undo", and a day form sent without JavaScript are refused when the day holds something the page
  did not show; nothing is written, and the message asks to reload. Un-ticking the period is refused when the
  day has become a cycle start, or when the un-tick would now reach further than the question the page asked:
  the box is ticked again, and un-ticking it once more asks about what it would do now. Clearing a temperature
  is refused when its time, site or "new thermometer" mark was added since. A script that sends none of the new
  `shown_day` field is handled as before.

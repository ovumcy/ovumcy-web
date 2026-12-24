### Fixed

- **An old Settings page no longer puts the previous period start back.** The cycle form sends the start on
  every save, so changing only the cycle length on a page opened earlier, or in another tab, restored the
  start that page had been opened with and could take the newer one off the calendar. Now a start you did not
  edit is left as it is. If you did edit it and it has changed elsewhere since, nothing in the form is saved
  and you are asked to reload the page. A script that sends `last_period_start` alone works as before; it can
  add `last_period_start_shown` to get the same check. A Settings page still open from before the upgrade
  must be reloaded once.

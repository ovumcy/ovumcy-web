### Fixed

- **An old first-run page no longer replaces the last period start.** If the first setup step was answered in
  one tab and then in another tab opened earlier, the second answer, a date or "later", overwrote or removed
  the date you had just saved. The older page now saves nothing and asks you to reload. A script that does
  not send `shown_start` works as before.

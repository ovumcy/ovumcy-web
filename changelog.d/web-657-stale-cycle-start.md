### Fixed

- **A page left open no longer edits or replaces a cycle start on outdated information.** Settings refuses an
  edited last period start when another device, further east, has since saved a date the page could only show
  as today; nothing of the form is saved. The "replace" question is asked again when a start it named has
  turned certain or uncertain since. Marking a future day that the stored start has since ruled out now
  reloads the page. A script that sends neither of the new `last_period_start_stored` and `replace_shown`
  fields is handled as before.

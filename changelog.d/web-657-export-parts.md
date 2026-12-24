### Fixed

- **An export and a restore keep every day under its own date in every time zone.** A few zones skipped a
  whole day once, such as Samoa on 30 December 2011. For an owner in such a zone, a day saved under that
  date was exported under the date before it, so a restore skipped it as a day the account already had, and
  the cycles numbered in the file started a day early. A restore also refused such a date in a file; it now
  brings the day back under it. The export range takes such a date as well. Entering a day the zone never had
  is still refused.
- **A symptom keeps one name in the whole export.** Names are read when the download begins, so one renamed
  while a long export is on its way does not come back from a restore as two symptoms.

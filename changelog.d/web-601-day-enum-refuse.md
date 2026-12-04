### Fixed

- **An unknown pregnancy test, LH test or sex activity value no longer erases the stored one.** A
  day write (`PUT` or `PATCH`) naming `pregnancy_test`, `lh_test` or `sex_activity` with a value
  outside its vocabulary is now refused with 400 and nothing is stored. Before, it was stored as
  none, so a PATCH with `pregnancy_test=maybe` erased a recorded positive test and lifted the
  prediction pause. API clients that sent such values now get 400 instead of a silent `none`.

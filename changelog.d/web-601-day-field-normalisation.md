### Fixed

- **A recorded positive pregnancy test pauses predictions whatever its stored spelling.** A day
  stored as `POSITIVE` or ` Positive ` (a hand edit) already read as positive everywhere else,
  but the prediction pause compared the raw value and stayed off.
- **An invalid value no longer erases a stored day field.** A day write naming `sex_activity`,
  `cervical_mucus`, `pregnancy_test` or `lh_test` with a value outside its vocabulary is now
  refused with 400. Before, it was stored as none, so a PATCH with `cervical_mucus=foo` cleared
  the mucus pair and one with `pregnancy_test=maybe` cleared a positive test.
- **Flow and BBT site read normalised.** The day API, the day editors and the day summary show
  the flow and the BBT site of a day stored with padding or different letter case.

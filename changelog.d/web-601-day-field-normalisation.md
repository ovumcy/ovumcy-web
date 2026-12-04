### Fixed

- **A recorded positive pregnancy test pauses predictions whatever its stored spelling.** A day
  stored as `POSITIVE` or ` Positive ` (a hand edit) already read as positive everywhere else,
  but the prediction pause compared the raw value and stayed off.
- **An invalid `cervical_mucus` no longer erases the mucus pair.** A day write naming
  `cervical_mucus` with a value outside its vocabulary is now refused with 400, as an invalid
  `mucus_sensation` or `mucus_appearance` already was. Before, it was stored as none, so a PATCH
  with `cervical_mucus=foo` cleared the pair.
- **Flow and BBT site read normalised.** The day API, the day editors and the day summary show
  the flow and the BBT site of a day stored with padding or different letter case.

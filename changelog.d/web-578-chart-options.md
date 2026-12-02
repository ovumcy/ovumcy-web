### Added

- **The BBT chart can lay the previous cycle over this one.** A "Show the previous cycle" switch under
  the stats chart draws the previous completed cycle's readings as a dotted line by cycle day, and the
  readings table gains a matching column. The overlay stops at the last day this cycle has charted, so
  it never reaches a day not yet lived, and it carries no coverline or marker of its own: it is a
  comparison, not a forecast. The switch is off until turned on and is remembered in the browser. The
  previous cycle needs at least five readings to be shown.

### Changed

- **Fahrenheit readings on the BBT chart keep two decimals.** The table, the hover readout, the
  coverline label and the summary print a °F reading to the hundredth (97.61 °F rather than 97.6 °F),
  as the day editor already did; Celsius stays at the tenth and the axis keeps one decimal.

### Fixed
- **Large histories export and chart quickly again.** The cycle export, the CSV and JSON exports and the
  stats cycle history read each cycle's own days instead of the whole history once per cycle, and the
  "far from your usual time" note is computed in time bounded by the minutes of the day rather than
  cubic in the cycle's readings. About four years of daily readings exported in tens of seconds before;
  the output is unchanged, and an export stops when its request is cancelled.

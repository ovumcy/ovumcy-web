### Added

- **BBT measurement details.** A new tracking setting, "BBT measurement details" (off by default), adds the
  time of the reading, where it was taken (oral, vaginal, rectal or armpit) and a "new thermometer" marker
  beside the temperature in the day editor. The stats table notes a reading taken an hour or more from your
  usual time (the median of the cycle's other readings, once there are three) and marks a new thermometer.
  The note is information only: it never changes the temperature-shift check. The export carries the
  details (`bbt_time`, `bbt_site`, `new_thermometer` in JSON; `BBT time`, `BBT site`, `New thermometer` in
  CSV); an older export imports without them.

### Changed

- **Cervical mucus is recorded as two observations.** The day form asks what you feel (nothing felt, dry,
  moist, wet / slippery) and what you see (nothing seen, thick / creamy / sticky, clear / stretchy)
  instead of one combined choice. Existing days carry over: dry and moist become the sensation, creamy and
  egg white the appearance, so no past estimate changes. The ovulation estimate's mucus fallback now takes
  the more fertile of the two as the peak, so a wet, slippery feeling counts as well as clear, stretchy
  mucus, and the dashboard's mucus badge reads "Peak-type mucus logged today". The export adds
  `mucus_sensation` and `mucus_appearance` (JSON) and `Mucus sensation`, `Mucus appearance` (CSV, last
  columns); `cervical_mucus` stays, derived from the pair, and an older export imports through it.

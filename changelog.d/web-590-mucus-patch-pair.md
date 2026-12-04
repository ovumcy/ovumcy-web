### Fixed

- **An older client that sends back the one-field `cervical_mucus` value it read no longer overwrites the day's sensation and appearance.** A `PATCH` naming only `cervical_mucus` keeps the stored pair when the value matches what the pair already reads as (for example a wet sensation with creamy mucus, which reads `eggwhite`); a different value still replaces the pair.

### Changed

- **The day CSV export gains eight columns at the end.** In order after `LH test`: `BBT excluded`, `BBT time`, `BBT site`, `New thermometer`, `Mucus sensation`, `Mucus appearance`, `Cycle number`, `Cycle day`. Existing column positions are unchanged, so a consumer reading by position keeps working; one reading by header name sees the new names. The separate cycle-summary CSV (`/api/v1/exports/cycles`) is a new file with its own header row.

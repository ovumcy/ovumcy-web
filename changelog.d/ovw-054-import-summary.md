### Changed

- **A restore says how many days it corrected.** A JSON import that drops an out-of-vocabulary or out-of-range value, a temperature detail with no reading, a period-only mark on a non-period day, a custom symptom name the symptom rules refuse, or cuts notes over the length cap still restores the day, and now counts it: the JSON answer carries `adjusted` (a subset of `added`), the audit line records it, and the success message adds "N of them with values left out or shortened."

### Fixed

- **Ovulation reminder after a confirmed temperature shift.** The webhook reminder pass now knows
  whether an account tracks basal body temperature, so once the temperatures have confirmed the
  shift it no longer sends the superseded projected ovulation day. Nothing new leaves the
  instance: only the existing reminder is withheld.

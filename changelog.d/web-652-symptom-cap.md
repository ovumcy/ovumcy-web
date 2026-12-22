### Changed

- **An account can hold at most 200 custom symptoms.** Hidden ones count. Adding another in Settings
  is refused with `409 custom symptom limit reached`, and a restore that would go past the limit is
  refused whole; before, a restore could add 200 on top of any number. An account already past the
  limit keeps every symptom and only cannot add more.

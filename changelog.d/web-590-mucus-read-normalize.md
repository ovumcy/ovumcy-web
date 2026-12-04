### Fixed

- **Day reads show cervical mucus from the stored sensation and appearance, not a raw legacy value.** The day API's `cervical_mucus` (and the pair, for a row that only has the old one-field value) and the day summary's mucus block now come from the same helper, so a value stored with stray case or spaces (for example ` NONE `) no longer shows an empty mucus block or reaches API clients unnormalised.

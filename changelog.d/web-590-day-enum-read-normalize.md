### Fixed

- **Day reads normalise sex activity, pregnancy test and LH test like they already do the mucus.** The day API and the day summary read these three through the same normalising helpers, so a value stored with stray case or spaces (for example ` NONE `) no longer opens an empty observations block or reaches API clients unnormalised.

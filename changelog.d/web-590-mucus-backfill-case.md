### Fixed

- **A cervical mucus value stored with different case or spacing carries over.** Migration `052`
  gives a day whose `cervical_mucus` reads, say, `Eggwhite` or ` dry` the sensation and appearance
  migration `051` gives the canonical value, and stores that value in lowercase. Before, such a day
  kept an empty pair, and a later write naming that pair could erase the observation. Only a hand
  edit or an import that bypassed validation could store such a value.

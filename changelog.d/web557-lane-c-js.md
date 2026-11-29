### Changed

- **The onboarding date picker is one Tab stop.** As on the calendar page, Tab reaches the month once (the selected day, else today) and the arrow keys move by a day or a week, skipping days that cannot be picked. Picking a day from the keyboard keeps focus on it instead of dropping it when the month redraws.
- **The cycle and period length sliders read their value in words.** In onboarding and in Settings, a screen reader now hears "28 days" (pluralised in every language) instead of the abbreviated readout, and the onboarding sliders announce their helper text.
- **The chart script loads only on the stats page**, so other pages download less.

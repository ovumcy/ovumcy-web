### Fixed

- **A restore brings back the last period also when the setup was finished first.** The setup writes the start it is told, and with auto-fill on the days after it. A restore took those for days the person had recorded and left the backup's flow, temperature, symptoms and notes of them out. It now puts the file's day in the place of one that only the auto-fill, the setup or the start date in Settings wrote and nobody has saved since; such a day counts in `added`. A day a person recorded stays as it is, and so does the start named in the setup where the file has no period that day.

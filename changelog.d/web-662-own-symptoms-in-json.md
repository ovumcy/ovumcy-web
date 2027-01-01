### Fixed

- **Your own symptoms survive a move by JSON.** A restore brought them back by name only: with the standard icon and colour, and hidden ones in view again. The JSON export now carries one more optional list, `custom_symptoms`, with the name, icon, colour and hidden state of each, and a restore creates them so. A symptom the account already has under that name keeps its own. The list names all your symptoms, hidden and never used ones included, whatever dates you choose; the export section in Settings says so. Files from earlier releases restore as before, and the CSV file is unchanged.

  An account with more than 200 symptoms of its own from an earlier release can no longer restore its JSON export into an empty account, also when its days name fewer. It moves with a copy of the database ([Size limits](docs/export.md#size-limits)).

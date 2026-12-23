### Changed

- **Restoring a backup takes only a file whose name ends in `.json`.** Exports saved by Ovumcy already have
  that name. Any other file is refused before it is sent, and the message says what to do: choose the JSON
  export, or change the ending back if the file was renamed.

### Changed

- **Restoring a file is stricter.** A day that names a word Ovumcy does not know, such as
  `"flow": "extreme"`, is now left out and counted as ignored; it used to be saved with that word
  dropped. Correct the word and restore the file again to add the day.

### Security

- **`POST /api/v1/imports/json` accepts only `Content-Type: application/json`.** Any other type, or
  none, is refused with `415 unsupported_media_type`. The restore in Settings already sends it; a
  script of your own may need the header.

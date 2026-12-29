### Fixed

- **Operator commands no longer create an empty database at a mistyped `DB_PATH`.** On SQLite every subcommand except `ovumcy users create` now refuses a path with no file behind it and names the path. A script that ran `ovumcy users list` before the server's first start has to start the server or run `users create` first.
- **A mistyped command beside a running server starts nothing.** ovumcy used to begin a server start for a word it did not know. It now refuses when its address is already in use; where no server is listening it still starts one, with a warning that the word was ignored, so a deployment that passes such a word keeps starting.
- **A `DB_PATH` that contains `?` runs with every database setting.** The driver takes the part from the `?` on as options, and the first setting of the app, the enforcement of foreign keys, was lost. The same file as before is opened, a second, empty file is no longer created, and a warning names the file in use.
- **One damaged row no longer stops a start or `ovumcy reencrypt-fields`.** A provider sign-out record with an unusable owner or key is left as it is, and the rest of the encrypted fields are still checked. `ovumcy reencrypt-fields` still ends with an error that counts such a record; running it again does not change that until the record has expired and the server has deleted it.

### Security

- **`ovumcy repair symptom-names` prints symptom names with control characters escaped.** Letters of every alphabet are printed as before.

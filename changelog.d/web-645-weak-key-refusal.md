### Security

- **A new server refuses a weak `SECRET_KEY`.** A key with fewer than 10 distinct characters, one
  repeated block, or a UTF-16 file with less than 32 characters of text stops the first start and
  `ovumcy users create`; the message says how to generate a good key. `SECRET_KEY_ALLOW_WEAK=true`
  starts anyway and prints a warning on every start. Servers that have already run are not affected:
  they start under their present key and are warned.
- The warning about a key file that other users can read is now the last start-up line and gives the
  commands that fix it. It never stops the start. See
  [Key file permissions](https://github.com/ovumcy/ovumcy-web/blob/main/docs/self-hosted.md#key-file-permissions).

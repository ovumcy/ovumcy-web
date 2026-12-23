### Security

- **The audit line of an export is written when the download ends.** A long export was logged as a success
  when its first bytes went out, and one the client dropped stayed a success. Each JSON or CSV export now
  leaves one line that says how it ended: sent whole, broken off, not read to the end by the client, or
  stopped because the session ended.

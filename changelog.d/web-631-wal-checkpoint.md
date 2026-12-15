### Security
- **Deleting a cycle-day reminder no longer lingers in the SQLite journal.** Like deleting a day, deleting a reminder rule now checkpoints and truncates `ovumcy.db-wal` as soon as the delete commits, so a copy of the data volume taken afterwards no longer holds the reminder's label until the next automatic checkpoint or restart.

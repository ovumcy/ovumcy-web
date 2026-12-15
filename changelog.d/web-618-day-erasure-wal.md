### Security
- **Deleting a day or clearing a note no longer lingers in the SQLite journal.** Like clearing all data and deleting the account, deleting one day and saving a day whose note was cleared now checkpoint and truncate `ovumcy.db-wal` as soon as the write commits, so a copy of the data volume taken afterwards no longer holds the erased note until the next automatic checkpoint or restart.

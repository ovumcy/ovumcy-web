### Fixed

- **Breaking (API shape): restoring a JSON export no longer drops custom symptoms silently.** A file naming more than 200 new custom symptoms used to restore its days with the extra names left out, and a storage error while creating one was skipped the same way; a later restore of the same file skipped those days, so the gap stayed. Such a file is now refused whole with its own message (`400 import file names too many new symptoms`), and a storage error fails and rolls back the restore.

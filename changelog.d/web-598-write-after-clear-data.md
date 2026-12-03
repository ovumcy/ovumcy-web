### Security

- **No day write or import outlives a data wipe.** A day save, delete, cycle-start mark or JSON import whose request was signed in before "Clear all data" could commit after the wipe and leave that entry behind. Each of these writes now re-checks the session against the account inside its transaction and writes nothing when the wipe has revoked it.

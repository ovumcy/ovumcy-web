### Fixed

- **A restore either succeeds whole or writes nothing.** The onboarding start a backup carries now commits in the same transaction as its days, and the account read it needs runs before anything is written, so an import can no longer report a failure over days it has already saved.
- **A restore keeps one cycle start per period.** A start in the file that falls inside a period that already has a start is dropped, and two starts in one new period keep only the earlier, the same rule a day save holds.

### Security

- **Symptom edits, the period tip and Settings saves no longer outlive a data wipe.** Creating, renaming, hiding or restoring a custom symptom, dismissing the period tip, and saving cycle, usage-goal, tracking, timezone, reminder or once-tip preferences now run under the same session check as day saves, so a request signed in before "Clear all data" can no longer bring a symptom back or a reset preference back after the wipe. Such a request now answers as a signed-out session (401).

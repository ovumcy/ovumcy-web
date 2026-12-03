### Security

- **Symptom edits and the period tip no longer outlive a data wipe.** Creating, renaming, hiding or restoring a custom symptom, and dismissing the period tip, now run under the same session check as day saves, so a request signed in before "Clear all data" can no longer bring a symptom back or change one after the wipe. Such a request now answers as a signed-out session (401).

### Fixed

- **A reminder is no longer sent twice because its receiver answered late.** If a webhook address takes the request and gives no answer in time, nobody can tell whether the reminder arrived. Ovumcy now counts it as not confirmed and does not send it again, also when the server stops while it waits. Settings and `ovumcy notify` say "not confirmed"; before, this was a failed delivery that the next run repeated.
- **A reminder that could not be delivered is tried again the same day.** The built-in scheduler tries again every hour until the day ends, so an address that was down in the morning still gets its reminder. Before, it waited for the next day, and a reminder due on that one day was lost.
- **`ovumcy notify --fail-on-delivery-error` also fails when an owner's data cannot be read.** An owner whose stored address, day entries or cycle-day reminders could not be read was skipped and the command reported success. It now lists these owners, on a dry run too.
- **Moving a cycle-day reminder to another day and back while reminders are being sent no longer makes it arrive twice.**

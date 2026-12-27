### Fixed

- **Without JavaScript, an entry typed after the sign-in has ended is no longer lost.** Saving a day after 30 minutes
  without use, or after the session was ended elsewhere, now answers with a page that holds the whole entry. Sign in
  from it in a new tab, return and press Save, within an hour. The server stores nothing of it until then, and it is
  given back only to the browser of the account that opened the day. A page left open for longer than an hour is
  refused without the entry; the message says that the browser's own Back may still show it. If the account's data
  was cleared meanwhile, the save after the sign-in can be refused, for example because a custom symptom of the entry
  no longer exists; then only the note comes back.

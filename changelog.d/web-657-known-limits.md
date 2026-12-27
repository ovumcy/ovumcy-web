### Changed

- **Known limit: closing the dashboard at once can lose the last changes.** The page saves about two seconds after
  a change, or as it closes, and a closed page cannot tell you that this save was refused. If a field was hidden in
  Settings in another tab and you change it on the older page together with others, then close the page within those
  seconds, none of these last changes is stored. v3.0.1 left out the hidden field and stored the others. The same
  happens with a symptom renamed since, a value whose period or temperature was removed elsewhere, and an un-tick
  that would now clear more days. What was stored before stays. Wait for "Saved" before you close the page.
- **Known limit: a server restart between the last two saves of a closing page.** If you change a field again while
  it is still being saved and close the page, and the server restarts in between, the second value is refused and
  the first one stays. v3.0.1 stored the second. Several server processes on one database, which is not a supported
  setup, can do the same without a restart. Both limits are planned for 3.2.

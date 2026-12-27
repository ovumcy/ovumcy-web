### Fixed

- **Choosing "keep mine" or "take theirs" no longer clears a field the page was opened without.** If a note,
  temperature or another kind of data was hidden in Settings when the page opened and shown again before the
  choice, either button could delete its stored value. The form now shows the field with what is stored.
- **A save that arrives late no longer replaces a newer one of the same page** when five or more saves went
  unanswered in between. The limits are those of the order of saves: five minutes, one server process and no
  restart in between. A page the browser brings back also learns whether the save it left with was stored.
- **Deleting a day removes exactly the filled days its question counted.** If the page's own tick had filled more
  days and the answer was lost, the delete is refused and asks again. A delete the browser sends twice removes
  nothing the second time.
- **Without JavaScript, a day save refused because of what it holds or what changed since gives your note back**
  on the page that says why, to copy before you return to the day. Other fields are filled in again by hand.

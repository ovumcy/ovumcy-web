### Fixed

- **Choosing "keep mine" or "take theirs" no longer clears a field the page was opened without.** If a note,
  temperature or another kind of data was hidden in Settings when the page opened and shown again before the
  choice, either button could delete its stored value. The form now shows the field with what is stored.
- **A save that arrives late never replaces a newer one of the same page**, also after five or more saves went
  unanswered. A page that comes back after being closed also knows whether its last save was stored.
- **Deleting a day removes exactly the filled days its question counted.** If the page's own tick had filled more
  days and the answer was lost, the delete is refused and asks again. A delete the browser sends twice removes
  nothing the second time.
- **Without JavaScript, a refused day save gives your note back** on the page that says why, to copy before you
  return to the day. Other fields are filled in again by hand.

### Fixed

- **Marking a cycle start no longer loses what you typed.** The mark reloads the page, and a note or any other
  edit in the open calendar day that was not saved yet disappeared without a word. Now the edits are saved
  first and the mark follows only when that save succeeded. If it did not, or if it comes back with a warning
  about the day, nothing is marked, the text stays, and you can press the button again. On the dashboard,
  text typed right before a mark or a goal switch was missing after the reload, and was lost if its automatic
  save had failed; it is now saved first in the same way.

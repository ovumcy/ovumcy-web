### Fixed

- **An entry sent from today's journal with Enter stays on the page until it is saved.** If Ovumcy
  refused the save or could not be reached, the journal still counted the entry as saved: after
  midnight, when a cycle start was marked or when the goal was switched, the page reloaded and the
  typed value was gone. Now it counts as not saved, and the page stays until the save is accepted.
- **Leaving the journal no longer asks about an entry that is already saved.** After a save sent with
  Enter got no answer and "Try again" succeeded, the page still asked before leaving and did not move
  on to the new day.

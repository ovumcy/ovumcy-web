### Fixed

- **Marking a cycle start keeps the day's flow whatever its stored spelling.** A day stored with
  flow ` Light ` or `LIGHT` (a hand edit) is now saved as light when it is marked as a new cycle
  start; before, the cycle start saved it as none.
- **A double-clicked «Finish» on onboarding step 2 lands on the dashboard** in the no-JS, HTMX and
  JSON shapes, as a double-submitted onboarding completion already does, instead of an error.

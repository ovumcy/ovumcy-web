### Fixed

- **Marking a cycle start no longer removes another start without asking.** In a time zone west of UTC, a
  start marked on the sixth day after the last recorded period day silently took the mark off the start
  before it, and could move the saved last period start. In every zone the same happened when the automatic
  filling of period days reached the next period, and to a start marked as uncertain beside the new one. Now
  a mark that raises no question leaves every other start alone. The question also comes up for a start stored
  under a date your time zone skipped.
- **A restore gives back every cycle start in the file, with its "uncertain" mark.** Two starts can end up in
  one period when a day between them is entered later; a restore kept only the first and did not say so. When
  the account already has a start in that period, that one stays, the day from the file is restored without
  its mark, and the day is counted among those with values left out.

### Fixed

- **Marking a cycle start reads the day's other fields as a partial edit does.** A hand-edited
  stored value outside its range (a mood of 9, an unknown cycle factor) is now dropped when the day
  is marked as a new cycle start, as it already was when another field of the day is edited;
  before, the cycle start wrote it back unchanged or was refused.

### Fixed

- **A restore leaves a cycle start you marked by hand alone, also on Windows.** With auto-fill off, a restore could take a start marked by hand, on the date the account names as its last period start, for the one the setup wrote, and put the backup's day in its place. It tells the two apart by the day having been saved again after it was created, and the Windows clock could give both writes the same time. A saved day now always carries a later time than its creation.

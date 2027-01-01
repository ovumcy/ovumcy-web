### Internal

- **Reminders and the server's own start and stop run under the race detector.** Until now the required race checks covered neither the reminder scheduler nor the code that starts the server, stops it in order and counts refused connections. A new check reads the code for packages that start goroutines or hold locks and fails when no race check runs one of them.
- **The slowest database test lanes have more parts.** `internal/db` leaves the lane it shared with the other packages and runs in four parts of its own, and its race check runs in six parts, not four. No time limit changed. `scripts/racepartition` still gives every test to exactly one part, prints how many it gave, and refuses a split that would leave a part with no test.

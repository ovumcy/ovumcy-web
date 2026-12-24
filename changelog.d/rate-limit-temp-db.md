none

Test-only: the rate-limit test helper closes its SQLite database and keeps it in the test's own
temporary directory, so a run on Windows no longer leaves database files behind.

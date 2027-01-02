### Fixed

- **Two saves at the same moment no longer pass an account's limit on PostgreSQL with a changed default.** This
  concerns only servers where `default_transaction_isolation` is set to `repeatable read`. There, two saves at
  once could store one day, one custom symptom or one cycle-day reminder more than the limit allows. The setting
  is now ignored for these writes, as it already was for sign-outs and account changes. Nothing changes with
  PostgreSQL's own default or with SQLite.

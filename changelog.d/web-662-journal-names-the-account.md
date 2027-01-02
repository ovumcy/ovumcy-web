### Fixed

- **A command that cannot look up its account stops and says so.** When the database does not answer
  the lookup, `users delete`, `reset-password`, `webhook set` and `link-oidc-identity` change nothing and
  report the cause. `users create` has created the account by then: it reports that its row in the
  operator journal names none. A handle that belongs to no single account is no failed lookup: the
  command runs and answers as before.
- **An erasure on PostgreSQL clears the account's id from the operator journal at any default
  isolation level.** The erasure and the write of the journal row run at `read committed`, also where
  the operator set the database's default to `repeatable read`.

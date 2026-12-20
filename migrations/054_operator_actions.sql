-- WEB-644: a persistent journal of operator CLI actions, so the server can say at
-- its next start what the command line changed while it was not looking.
--
-- One row per state-changing operator command (users create, users delete,
-- users set-email, reset-password, webhook set, link-oidc-identity, repair, a
-- notify pass that delivered or failed something). A read-only command writes
-- nothing. outcome is one of ok, refused or failed.
--
-- target_user_id deliberately carries NO foreign key. The row has to survive the
-- erasure of the account it names, and it holds no personal data: the command
-- name, an id, an outcome, and in flags only option NAMES such as --full, never
-- an option value. No email, password, token, URL or free text is ever stored
-- here.
--
-- reported_at is NULL until a server start has printed the row once. The boot
-- pass prints the unreported rows, stamps them, and deletes rows older than 400
-- days.
--
-- Restoring a database backup rolls this table back with everything else, so
-- the journal then ends at the backup. Rollback (forward-only repo) is a DROP
-- TABLE of this one table and is documented in the commit body.
--
-- NOTE: keep prose in this file free of semicolons -- the migration runner
-- splits statements on the semicolon character.

CREATE TABLE IF NOT EXISTS operator_actions (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  occurred_at DATETIME NOT NULL,
  command TEXT NOT NULL,
  target_user_id INTEGER,
  outcome TEXT NOT NULL,
  flags TEXT NOT NULL DEFAULT '',
  reported_at DATETIME
);

CREATE INDEX IF NOT EXISTS idx_operator_actions_occurred_at
  ON operator_actions (occurred_at);

-- Postgres mirror of migrations/054_operator_actions.sql (WEB-644): the
-- persistent journal of operator CLI actions. Same version number so schema
-- history stays aligned across engines.
--
-- No foreign key on target_user_id: the row survives the erasure of the account
-- it names and holds no personal data. flags holds option NAMES only, never a
-- value. reported_at is NULL until a server start has printed the row.
--
-- NOTE: keep prose in this file free of semicolons -- the migration runner
-- splits statements on the semicolon character.

CREATE TABLE IF NOT EXISTS operator_actions (
  id BIGSERIAL PRIMARY KEY,
  occurred_at TIMESTAMPTZ NOT NULL,
  command TEXT NOT NULL,
  target_user_id BIGINT,
  outcome TEXT NOT NULL,
  flags TEXT NOT NULL DEFAULT '',
  reported_at TIMESTAMPTZ
);

CREATE INDEX IF NOT EXISTS idx_operator_actions_occurred_at
  ON operator_actions (occurred_at);

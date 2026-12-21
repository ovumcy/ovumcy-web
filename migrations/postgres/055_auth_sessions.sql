-- Postgres mirror of migrations/055_auth_sessions.sql (WEB-647): the registry of
-- signed-in devices. Same version number so schema history stays aligned across
-- engines.
--
-- sid_hash is the SHA-256 of the session id, never the id. revoked_at is a
-- tombstone that keeps a revoked session refused until its token expires.
-- Rows go with the account (ON DELETE CASCADE) and expired rows are swept.
--
-- NOTE: keep prose in this file free of semicolons -- the migration runner
-- splits statements on the semicolon character.

CREATE TABLE IF NOT EXISTS auth_sessions (
  sid_hash TEXT PRIMARY KEY,
  user_id BIGINT NOT NULL,
  session_version BIGINT NOT NULL DEFAULT 1,
  created_at TIMESTAMPTZ NOT NULL,
  last_seen_at TIMESTAMPTZ NOT NULL,
  expires_at TIMESTAMPTZ NOT NULL,
  remembered BOOLEAN NOT NULL DEFAULT FALSE,
  revoked_at TIMESTAMPTZ,
  CONSTRAINT fk_auth_sessions_user FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_auth_sessions_user_id
  ON auth_sessions (user_id);

CREATE INDEX IF NOT EXISTS idx_auth_sessions_expires_at
  ON auth_sessions (expires_at);

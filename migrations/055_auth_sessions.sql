-- WEB-647: a registry of signed-in devices, so an owner can list their sessions
-- and sign one of them out without ending every other.
--
-- One row per issued auth session. sid_hash is the SHA-256 of the session id
-- carried inside the sealed auth cookie, never the id itself, so a copy of this
-- table is not a list of usable session handles. session_version is the account
-- auth_session_version the session was minted at. last_seen_at is when a request
-- last carried the session (written at a bounded rate). expires_at is the
-- token's own expiry and bounds how long a row is kept. remembered records
-- whether the sign-in asked to be remembered.
--
-- revoked_at is a tombstone, not a delete: a revoked session id must stay
-- refused until its token expires, and a cookie that was minted before this
-- table existed is registered on first sight, which would otherwise bring a
-- deleted row back to life.
--
-- Rows go with the account (ON DELETE CASCADE, and an explicit delete in the
-- erasure transaction) and expired rows are swept. Restoring a database backup
-- rolls the table back with everything else, and a restore also changes the
-- session epoch, which refuses every cookie issued before it. A downgrade to a
-- release without this table leaves it unused: such a release does not read it,
-- so a session revoked here would be honoured again until its version moves.
-- Rollback (forward-only repo) is removing this one table by hand and is
-- documented in the commit body.
--
-- NOTE: keep prose in this file free of semicolons -- the migration runner
-- splits statements on the semicolon character.

CREATE TABLE IF NOT EXISTS auth_sessions (
  sid_hash TEXT PRIMARY KEY,
  user_id INTEGER NOT NULL,
  session_version INTEGER NOT NULL DEFAULT 1,
  created_at DATETIME NOT NULL,
  last_seen_at DATETIME NOT NULL,
  expires_at DATETIME NOT NULL,
  remembered BOOLEAN NOT NULL DEFAULT 0,
  revoked_at DATETIME,
  CONSTRAINT fk_auth_sessions_user FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_auth_sessions_user_id
  ON auth_sessions (user_id);

CREATE INDEX IF NOT EXISTS idx_auth_sessions_expires_at
  ON auth_sessions (expires_at);

-- WEB-578: the owner's temperature measurement details, behind one opt-in
-- setting. users.track_bbt_details turns the fields on (off for every existing
-- account). Per day: the local minute of day the reading was taken (NULL when
-- not recorded), the measurement site ('' when not recorded) and a marker for
-- the first reading on a new thermometer. Every existing day reads as none.
--
-- Rollback: a later migration drops the four columns. The details are lost,
-- the readings are untouched.
--
-- NOTE: keep prose in this file free of semicolons -- the migration runner
-- splits statements on the semicolon character without stripping SQL comments.

ALTER TABLE users ADD COLUMN IF NOT EXISTS track_bbt_details BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE daily_logs ADD COLUMN IF NOT EXISTS bbt_time_minutes INTEGER;
ALTER TABLE daily_logs ADD COLUMN IF NOT EXISTS bbt_site TEXT NOT NULL DEFAULT '';
ALTER TABLE daily_logs ADD COLUMN IF NOT EXISTS new_thermometer BOOLEAN NOT NULL DEFAULT FALSE;

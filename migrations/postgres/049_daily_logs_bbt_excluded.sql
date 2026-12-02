-- WEB-578: the owner's per-day flag that leaves that day's temperature reading
-- out of the shift detection. The reading itself stays stored, charted and
-- exported. Every existing day reads as not excluded.
--
-- Rollback: a later migration drops the column. The flags are lost, the
-- readings are untouched.
--
-- NOTE: keep prose in this file free of semicolons -- the migration runner
-- splits statements on the semicolon character without stripping SQL comments.

ALTER TABLE daily_logs ADD COLUMN IF NOT EXISTS bbt_excluded BOOLEAN NOT NULL DEFAULT FALSE;

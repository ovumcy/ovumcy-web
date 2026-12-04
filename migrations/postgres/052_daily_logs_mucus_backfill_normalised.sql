-- WEB-590: migration 051 mapped a day only when cervical_mucus held exactly
-- dry, moist, creamy or eggwhite. A value that differs only in case or in
-- surrounding spaces ('Eggwhite', ' dry') kept a none/none pair, and the next
-- save writes cervical_mucus back from that pair, so the observation is lost.
-- The app never stores such a value. It comes from a hand edit or an import
-- that bypassed validation.
--
-- This backfill gives those days 051's mapping, read through
-- LOWER(TRIM(cervical_mucus)): dry and moist become the sensation, creamy and
-- eggwhite the appearance (eggwhite to stretchy). The same update stores the
-- canonical lowercase value in cervical_mucus. It touches only a day whose
-- pair still reads none for both while the normalised value names an
-- observation. A mapped day leaves that state, so a replay changes nothing.
-- A day whose pair is already set, and a value outside the vocabulary, stay
-- as they are.
--
-- Rollback: none needed, the change is a data fix with no schema. The original
-- spelling of a normalised cervical_mucus value is not kept, so going back
-- means restoring the pre-upgrade backup.
--
-- NOTE: keep prose in this file free of semicolons -- the migration runner
-- splits statements on the semicolon character without stripping SQL comments.

UPDATE daily_logs SET
  mucus_sensation = CASE LOWER(TRIM(cervical_mucus)) WHEN 'dry' THEN 'dry' WHEN 'moist' THEN 'moist' ELSE 'none' END,
  mucus_appearance = CASE LOWER(TRIM(cervical_mucus)) WHEN 'creamy' THEN 'creamy' WHEN 'eggwhite' THEN 'stretchy' ELSE 'none' END,
  cervical_mucus = LOWER(TRIM(cervical_mucus))
WHERE mucus_sensation = 'none' AND mucus_appearance = 'none'
  AND LOWER(TRIM(cervical_mucus)) IN ('dry', 'moist', 'creamy', 'eggwhite');

-- WEB-590: migration 051 mapped a day only when cervical_mucus held exactly
-- dry, moist, creamy or eggwhite. A value that differs only in case or in
-- surrounding whitespace ('Eggwhite', ' dry') kept a none/none pair, and a
-- later write that names that pair derives cervical_mucus from it, so the
-- observation is lost. The app never stores such a value. It comes from a
-- hand edit or an import that bypassed validation.
--
-- This backfill gives those days 051's mapping, read from cervical_mucus with
-- space, tab, line feed, vertical tab, form feed, carriage return and the
-- no-break space cut from both ends and ASCII
-- letters lowercased: dry and moist become the sensation, creamy and eggwhite
-- the appearance (eggwhite to stretchy). The same update stores that
-- canonical value in cervical_mucus. It touches only a day whose pair still
-- reads none for both while the normalised value names an observation. A
-- mapped day leaves that state, so a replay changes nothing. A day whose pair
-- is already set, and a value outside the vocabulary, stay as they are.
--
-- The app's reader trims more than this set: strings.TrimSpace also cuts the
-- other Unicode spaces (NEL, EM SPACE and the like). A day padded with one of
-- those keeps its none/none pair here, and the reader still maps it from
-- cervical_mucus (storedDayMucus), so the observation shows and a write that
-- names one half keeps the other.
--
-- Rollback: none needed, the change adds no schema. The original spelling of
-- a normalised value is not kept. Deleting the 052 row from schema_migrations
-- lets a 051 binary start again, and a later replay matches no row.
--
-- NOTE: keep prose in this file free of semicolons -- the migration runner
-- splits statements on the semicolon character without stripping SQL comments.

UPDATE daily_logs SET
  mucus_sensation = CASE LOWER(TRIM(cervical_mucus, char(32, 9, 10, 11, 12, 13, 160))) WHEN 'dry' THEN 'dry' WHEN 'moist' THEN 'moist' ELSE 'none' END,
  mucus_appearance = CASE LOWER(TRIM(cervical_mucus, char(32, 9, 10, 11, 12, 13, 160))) WHEN 'creamy' THEN 'creamy' WHEN 'eggwhite' THEN 'stretchy' ELSE 'none' END,
  cervical_mucus = LOWER(TRIM(cervical_mucus, char(32, 9, 10, 11, 12, 13, 160)))
WHERE mucus_sensation = 'none' AND mucus_appearance = 'none'
  AND LOWER(TRIM(cervical_mucus, char(32, 9, 10, 11, 12, 13, 160))) IN ('dry', 'moist', 'creamy', 'eggwhite');

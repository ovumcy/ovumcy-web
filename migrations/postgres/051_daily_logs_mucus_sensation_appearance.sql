-- WEB-586: cervical mucus is recorded as two observations, the way the
-- symptothermal method reads it. mucus_sensation is what is felt at the vulva
-- (none = nothing felt, dry, moist, wet = wet or slippery) and
-- mucus_appearance what is seen (none = nothing seen, creamy = thick, creamy
-- or sticky, stretchy = clear or stretchy). cervical_mucus stays and is written
-- from the pair on every save, so export, restore and older readers keep their
-- one-field view.
--
-- Existing days are mapped from cervical_mucus: dry and moist become the
-- sensation, creamy and eggwhite the appearance (eggwhite to stretchy), and
-- none stays none for both. Every mapped day derives back to the value it
-- held, so no stored day changes its ovulation estimate. The backfill touches
-- only a day whose pair still reads none for both while cervical_mucus names an
-- observation, a state no write after this migration leaves, so a replay
-- changes nothing.
--
-- Rollback: a later migration drops the two columns. The split detail is lost,
-- cervical_mucus is untouched.
--
-- NOTE: keep prose in this file free of semicolons -- the migration runner
-- splits statements on the semicolon character without stripping SQL comments.

ALTER TABLE daily_logs ADD COLUMN IF NOT EXISTS mucus_sensation TEXT NOT NULL DEFAULT 'none';
ALTER TABLE daily_logs ADD COLUMN IF NOT EXISTS mucus_appearance TEXT NOT NULL DEFAULT 'none';
UPDATE daily_logs SET
  mucus_sensation = CASE cervical_mucus WHEN 'dry' THEN 'dry' WHEN 'moist' THEN 'moist' ELSE 'none' END,
  mucus_appearance = CASE cervical_mucus WHEN 'creamy' THEN 'creamy' WHEN 'eggwhite' THEN 'stretchy' ELSE 'none' END
WHERE mucus_sensation = 'none' AND mucus_appearance = 'none'
  AND cervical_mucus IN ('dry', 'moist', 'creamy', 'eggwhite');

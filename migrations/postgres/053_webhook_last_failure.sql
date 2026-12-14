-- Postgres mirror of migrations/053_webhook_last_failure.sql (WEB-612). Same
-- version number and basename so schema history stays aligned across engines.
--
-- NO BACKFILL: an upgraded row says "no failure recorded".
--
-- webhook_last_failure_reason is a coarse code from a closed vocabulary. It
-- never holds the remote status code, the response body, a timing or a
-- connect-error class. With WEBHOOK_BLOCK_PRIVATE_ADDRESSES on, every
-- network-side reason is merged into one generic code.
--
-- Written by UserRepository.MarkWebhookFailed, cleared by MarkWebhookDelivered
-- and everywhere webhook_last_delivered_at is cleared, plus on switching
-- delivery off.
--
-- ADD COLUMN IF NOT EXISTS keeps the migration idempotent across the postgres
-- test bootstrap and rolling deploys. Rollback is documented in the commit body.
--
-- NOTE: keep prose in this file free of semicolons.

ALTER TABLE users ADD COLUMN IF NOT EXISTS webhook_last_failed_at TIMESTAMPTZ;
ALTER TABLE users ADD COLUMN IF NOT EXISTS webhook_last_failure_reason TEXT;

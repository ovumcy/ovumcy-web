-- WEB-612 (GitHub #1491): the last FAILED webhook delivery, so an owner can see
-- why nothing arrived. Two nullable columns, no default, no backfill -- an
-- upgraded row says "no failure recorded", which is true of every send since
-- the upgrade.
--
-- webhook_last_failed_at is the notify pass's clock at the failed attempt.
-- webhook_last_failure_reason is a coarse code from a closed vocabulary
-- (services.WebhookFailureReason). It never holds the remote status code, the
-- response body, a timing or a connect-error class. With
-- WEBHOOK_BLOCK_PRIVATE_ADDRESSES on, every network-side reason is merged into
-- one generic code before it is written, and merged again when it is rendered.
--
-- Written by UserRepository.MarkWebhookFailed, pinned to the revocation epoch the
-- failing pass carried, and cleared by MarkWebhookDelivered on a later accepted
-- delivery. Cleared everywhere webhook_last_delivered_at is cleared -- an
-- endpoint change, a removal, the restore revocation, the operator forced reset,
-- a clear-data wipe -- and additionally when the owner switches delivery off.
-- Account deletion removes the row.
--
-- No index: read one row at a time by owner id on the settings path.
--
-- NOTE: keep prose in this file free of semicolons -- the migration runner
-- splits statements on the semicolon character.

ALTER TABLE users ADD COLUMN webhook_last_failed_at DATETIME;
ALTER TABLE users ADD COLUMN webhook_last_failure_reason TEXT;

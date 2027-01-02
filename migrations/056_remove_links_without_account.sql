-- WEB-662: remove provider links whose account no longer exists.
--
-- A row of oidc_identities ties a sign-in at an identity provider to an
-- account. When the account is gone the row is only a leftover: no page lists
-- it, it opens no account, and a person who signs in with that provider
-- identity is refused, because the link is found and its account is not.
--
-- The delete keeps every link whose account exists. users.id is a primary key
-- and never NULL, so NOT IN compares with a full list. Run again, it matches
-- nothing. A database restored from a backup that has not recorded this
-- migration gets it at its next start.
--
-- Rollback: the change adds no schema. A removed row comes back only from a
-- backup taken before the upgrade.
--
-- NOTE: keep prose in this file free of semicolons -- the migration runner
-- splits statements on the semicolon character without stripping SQL comments.

DELETE FROM oidc_identities WHERE user_id NOT IN (SELECT id FROM users);

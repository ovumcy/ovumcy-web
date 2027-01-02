-- PostgreSQL enforces the foreign key from oidc_identities to users, so a link
-- without its account cannot be stored and there is nothing to remove. This
-- file is recorded for version parity with the sqlite migration that removes
-- such links.

SELECT 1;

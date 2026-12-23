### Changed

- **The rollback notes say what happens to sign-ins.** Restoring the backup made before an upgrade can
  remove every owner's password, provider link and two-factor sign-in, under v3.0.x too. The self-hosting
  guide now says when that happens and how to let the owners back in.
- **The incident runbook covers this release**: how its search terms look with `LOG_FORMAT=json`, why a
  wrong password from the sign-in form is logged as `303`, what the lines about signed-out devices and
  restores mean, how to shut the account of a hostile owner on a shared server, and when a leaked
  `SECRET_KEY` calls for revoking every account.

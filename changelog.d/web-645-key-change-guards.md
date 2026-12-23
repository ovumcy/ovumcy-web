### Security

- **A key change is safer against a mistyped key.** A start no longer moves two-factor secrets in the
  format of the earliest releases to a new `SECRET_KEY` when only the old key opens them:
  `ovumcy reencrypt-fields` converts them, and two-factor sign-in is refused for those accounts until
  then. The command also refuses to run until a server of its own release has started with the key, and
  a run that is killed half way stays in the operator journal as `failed`.

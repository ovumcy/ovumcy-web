### Security

- **A refused start no longer repeats the value of a secret file setting.** When the file named by `SECRET_KEY_FILE`, `SECRET_KEY_PREVIOUS_FILE`, `DATABASE_URL_FILE` or `OIDC_CLIENT_SECRET_FILE` cannot be read, the error now gives the setting and the reason, without the path it was set to. Which files are accepted has not changed.

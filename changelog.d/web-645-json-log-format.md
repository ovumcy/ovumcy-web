### Added

- **Logs can be written as JSON.** `LOG_FORMAT=json` writes every line that goes through the process loggers as one JSON object per line: application and database messages, the request log and, with `AUDIT_LOG_ENABLED=true`, security events with their pairs as fields. Values are masked exactly as in the text format, which stays the default and is unchanged. Any other value of `LOG_FORMAT` refuses the start. The shipped compose files forward the key.

### Fixed

- **An internal error in a request is written to the log.** When the server recovered from a panic while
  answering a request, it returned the usual error page but left no line in the request log. The line is
  now there, with the status and the error.
- **A failed TLS connection to a webhook is named in the log.** An untrusted or expired certificate was
  logged as `reason=transport_error`, like an unreachable host; it is now `reason=tls_failed`.

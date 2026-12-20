### Fixed

- **Request logs name the path of a refused request.** A request refused by a rate limiter or the CSRF check, and an unknown path, used to log the path `/` in the request line, the `rate limit reached:` line and the security event. They now log the real path (feed tokens stay masked), with control characters escaped.

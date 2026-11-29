### Changed

- **The "Where your data lives" notice names the server.** On the registration and privacy pages it now opens with "Your data is stored on the server at" and the host you are on, instead of "this instance's server". Settings → Data carries the same sentence with a link to the full notice. The host is the one the request arrived on (honouring `X-Forwarded-Host` only from a trusted proxy); nothing is configured or fetched.

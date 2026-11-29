### Changed

- **A closed `/register` page now says registration is closed.** With `REGISTRATION_MODE=closed` the heading no longer reads "Create your account", and the page shows the same line as the sign-in screen: the host you are on and a link to where your data lives.
- **The "Where your data lives" notice names the server.** On the registration and privacy pages it now opens with "Your data is stored on the server at" and the host you are on, instead of "this instance's server". Settings → Data carries the same sentence with a link to the full notice. The host is the one the request arrived on (honouring `X-Forwarded-Host` only from a trusted proxy); nothing is configured or fetched.

### Security

- **A device you signed out stays signed out when the server clock was wrong.** A clock that ran days
  ahead and was then set right could bring an ended session back while its cookie was still valid.
- A recovery code typed with spaces is now masked in error lines, like one typed with dashes.
- The `auth.logout` audit line says `idle="true"` when the session was already past its idle limit.

### Fixed

- **Stopping the server no longer cuts off a save that is still running.** On `docker compose stop` or
  an update the server closed the database as soon as it took no new connections, so a request still
  open could lose its save. It now answers the open requests first, for at most 9.5 seconds, and then
  closes the database. If a request is still open then, it is cut off and the log says so.
- **A server that cannot take its port sends no reminders.** With the built-in scheduler on, a start on
  a port already in use ran the reminders first and failed seven seconds later. It now takes the port
  before the scheduler starts and fails at once.

### Changed

- **The run-from-source examples bind to localhost.** The README and CONTRIBUTING snippets set
  `LISTEN_ADDRESS=127.0.0.1`. The server's own default is unchanged: unset, it listens on every IPv4
  interface.

### Internal

- **The browser-test runner binds the app to `127.0.0.1`** unless `LISTEN_ADDRESS` names another
  address, so Windows Firewall no longer asks about each newly built test executable.

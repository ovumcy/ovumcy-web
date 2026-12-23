### Security

- **The server caps open connections at 1000.** Before, a client that had not signed in could open a few
  thousand connections, announce an upload on each and send nothing more; that filled the 512 MiB the
  example stacks give the app, and the server was stopped for lack of memory. Past the cap a new connection
  gets `503`, the open ones are served, and the log says so. A household does not come near the cap.
  Operators can set it with `MAX_OPEN_CONNECTIONS`, from 100 to 100000; an unusable value refuses the boot.
  See [Open connections](https://github.com/ovumcy/ovumcy-web/blob/main/docs/self-hosted.md#open-connections).

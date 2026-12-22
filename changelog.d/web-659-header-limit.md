### Fixed

- **Ovumcy works behind a forward-auth proxy.** A proxy that signs people in first, such as Authentik or Pangolin, adds identity headers to every request, and they did not fit the 4 KB Ovumcy allowed for request headers: every page answered `431` (`request_headers_too_large`). The limit is now 16 KB. Operators can set it with `REQUEST_HEADERS_MAX_BYTES`, from 4096 to 65536 bytes; an unusable value refuses the boot, and one above the default prints a line on every start. The server holds a buffer of this size for each open connection. ([#1661](https://github.com/ovumcy/ovumcy-web/issues/1661))
- **A very long unknown address no longer fills the log.** The request log cuts the path of a request that matches no page at 1024 bytes.

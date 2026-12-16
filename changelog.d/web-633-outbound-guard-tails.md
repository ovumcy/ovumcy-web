### Security

- **`ovumcy healthcheck` and `ovumcy readycheck` no longer follow redirects.** A 3xx from the probed listener now fails the probe. Before, the probe followed it to whatever address the redirect named (WEB-633).
- **The outbound-connection test covers more ground.** It now also checks every caller of the webhook deliverer, every `golang.org/x/oauth2` subpackage, and files left out of the build by OS or tag constraints. `SECURITY.md → Outbound connections` states what it still does not check: connections a dependency opens on its own (WEB-633).

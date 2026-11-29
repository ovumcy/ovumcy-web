### Added

- **Traefik reverse-proxy example stacks.** `docs/examples/reverse-proxy/traefik/` (SQLite) and `traefik-postgres/` join the Caddy and Nginx examples as supported public deployment paths: Traefik v3 routing from a file with no Docker socket mounted, Let's Encrypt over the TLS-ALPN challenge, and the dashboard, API and access log off. The operator guide lists them and gains "Using an Existing Traefik" for instances already running Traefik with the docker provider.

### Internal

- **Every reverse-proxy example stack is booted in CI.** On each published release, and on any change to the stacks, the check or the image build, a new workflow starts the Caddy, Nginx and Traefik stacks (SQLite and Postgres) as shipped and checks that the app's response headers arrive unchanged, that a client-sent `X-Real-IP` or `X-Forwarded-For` does not reach the app as the client address, that http redirects to https, and that sign-in works over HTTPS. `scripts/ci/proxy-stack-smoke.sh <stack>` runs the same check locally.

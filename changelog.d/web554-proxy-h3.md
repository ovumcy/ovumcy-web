### Changed

- **The Nginx and Traefik example stacks now serve HTTP/3.** All four stacks (`nginx`, `nginx-postgres`, `traefik`, `traefik-postgres`) publish `443/udp` next to `443/tcp` and announce HTTP/3 with an `Alt-Svc` header, so open UDP 443 in your firewall as well. If it stays closed, clients keep using HTTP/2. A spoofed `X-Real-IP` or `X-Forwarded-For` is discarded over HTTP/3 as over the other protocols (checked by the proxy-stack smoke).

### Changed

- **The Caddy example stacks now publish `443/udp`.** `caddy` and `caddy-postgres` already announced HTTP/3 with an `Alt-Svc` header but only published `443/tcp`, so clients could never use it. Open UDP 443 in your firewall as well; if it stays closed, clients keep using HTTP/2.

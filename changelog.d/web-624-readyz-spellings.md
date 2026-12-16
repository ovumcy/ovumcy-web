### Internal

- **The proxy stack smoke proves `/readyz` is refused at the edge in every spelling the app routes to it.** The spellings checked are case, repeated and trailing slashes, dot segments and percent-encoded letters. Caddy, nginx and Traefik match the decoded, normalised path, so the shipped examples already refuse all of them. The check now holds that per stack: each spelling must first reach `/readyz` directly, so a refusal is never credited for a path the app would not serve (WEB-624).

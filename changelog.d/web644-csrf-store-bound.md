### Security

- **Bounded form-token memory.** The server now remembers at most 100,000 form-protection tokens at once, dropping expired ones first and then the oldest, so anonymous page loads can no longer grow its memory without limit. A form whose token was dropped gets the usual "request refused" page and a fresh token on reload. With the audit log on, dropping live tokens to make room is reported in one throttled line per minute with a count, so a flood can be told from a token-less form post.

### Security

- **A signed-in account can no longer fill the server's memory with stalled restores.** The server sets
  aside a restore's declared size, up to 16 MiB, before the file arrives, and nothing limited how many one
  account could start and never finish. It now takes two restores larger than 256 KiB at a time, one per
  account; a further one gets `429` with `Retry-After: 30` and can be sent again. Compressed restores and
  ones of undeclared length count as large. See [Size limits](https://github.com/ovumcy/ovumcy-web/blob/main/docs/export.md#size-limits).

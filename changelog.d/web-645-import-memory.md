### Security

- **A small restore file can no longer take most of the server's memory.** A signed-in account could send a
  few KiB, compressed, that spelled millions of empty entries. The server set aside about 750 MiB before it
  refused the file, more than the 512 MiB the example stacks give the app. It now stops at the entry limit
  while it reads the file and does not hold long lists inside a day, so the same file takes about 80 MiB.
  Every file that restored before still restores.

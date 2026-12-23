### Security

- **A small restore file can no longer take most of the server's memory.** A signed-in account could send a
  few KiB, compressed, that spelled millions of empty entries. The server held about 490 MiB before it
  refused the file, and the example stacks give the app 512 MiB in all. It now stops at the entry limit
  while it reads the file and does not hold long lists inside a day, so the same file takes about 30 MiB.
  Every file Ovumcy exported still restores as before. In a file written by hand, a single text that takes
  more than 64 KiB is cut first, so a symptom name written that long is left out even if most of it was spaces.

### Changed

- **`ovumcy notify` says when it may send to private addresses.** The command reads its own environment, so a
  scheduled run could allow private, loopback and link-local webhook addresses while the server blocks them,
  and nothing showed it. Each such run now logs one warning. A closed instance that sends to its own network on
  purpose sees the line too and can ignore it.

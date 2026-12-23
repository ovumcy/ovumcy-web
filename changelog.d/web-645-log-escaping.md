### Security

- **An owner's webhook address can no longer add text to its log line.** A host that holds a space, a line separator or any other character outside visible ASCII is now written in quotes, with those characters escaped, in the log and in the output of `ovumcy notify --dry-run` and `ovumcy webhook`. Ordinary hosts are printed as before. Error texts and request paths now also have line separators, invisible characters and broken bytes escaped, not only control characters.
- **A failed database query no longer logs its values.** One kind of query, used by `ovumcy repair` among others, logged the values it searched for when it failed, and one of them can be the name of a custom symptom. Only the query text is logged now.

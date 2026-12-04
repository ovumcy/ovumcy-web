### Security

- **CSV export neutralises formulas hidden behind invisible characters.** A cell is now checked at its first visible character, past leading spaces, non-breaking and zero-width spaces and byte-order marks, and full-width `＝ ＋ － ＠` count as formula starts.
- **A calendar-feed token stays masked in the request log on a mistyped feed address.** A path segment that holds the token next to other text (for example `<token>.ics.bak`) now has the token run masked as well.
- **A refused language switch reflects only a plain page path.** Its back link keeps the allowlisted query only and falls back to `/` for any other `next` value.

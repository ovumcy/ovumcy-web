### Changed

- **Header right edge.** The header ends in two round icon buttons, the theme switch and a settings gear, each with its own accessible name; the gear marks itself as the current page on Settings. On a phone the header keeps the logo and the theme switch, and the «Menu» button with its account panel is gone: the bottom tab bar already reaches Settings. The header no longer shows the account's display name.
- **Sign out moved to Settings → Account.** It is the same confirmed sign-out as before, a plain form post protected by the CSRF token, now at the end of the account card.

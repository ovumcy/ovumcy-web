### Security
- Blanking a cycle-day reminder's label now reads the stored label inside the update's own transaction, so a concurrent edit of the same rule can no longer skip the write-ahead-log cut that follows a blanked label.
- The security documents now declare what the code already did: deleting the last account reopens first-owner sign-up; a spent IPv6 `/56` or `/48` sign-in gate refuses every account's correct password from that prefix for the rest of the window; a display-name change or blank can stay in the SQLite write-ahead log until a checkpoint; the Content-Security-Policy reporting directive and the HSTS preload token are accepted omissions. The logging policy lists all ten always-on lines that name an owner and the raw-error WAL-truncate warning, and the password policy names the current "password too long" error.

### Fixed
- The privacy page's fallback meta description no longer says "Zero data collection"; it matches the translated text ("No analytics or tracking").

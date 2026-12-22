### Security

- **Breaking (configuration): webhook addresses must be `https` on port 443 or 8443.** **A stored
  `http://` address, or one on another port, stops receiving reminders after the upgrade.** The owner
  sees why on the settings page, and the server logs at start how many stored and enabled addresses
  are refused. To keep the old behaviour set `WEBHOOK_ALLOW_HTTP=true` (adds port 80) and list the
  ports in `WEBHOOK_ALLOWED_PORTS`, or set it to `any`. A value that cannot be read refuses the start.
  Nothing stored is rewritten or deleted.

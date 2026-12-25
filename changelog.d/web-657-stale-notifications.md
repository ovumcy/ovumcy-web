### Fixed

- **An outdated Settings page no longer overwrites notification settings.** A webhook Save or
  Remove, or a cycle-day reminder add, save or removal, sent from a page loaded before the
  settings changed elsewhere, writes nothing and shows the current state. It can no longer turn
  delivery or a label back on, restore an old address, label or hour, send a label to an address
  the page did not name, or delete a rule or address edited since. API callers may send
  `shown_webhook`, `shown_rule` and `shown_webhook_address`; a caller without them behaves as
  before. `DELETE /api/v1/users/current/webhook` can now answer
  `409 webhook settings changed elsewhere`, and the reminder routes
  `409 cycle day reminder changed elsewhere`, to a caller that sends them.
- **"Remove endpoint" without JavaScript keeps the notification types.** It used to switch both
  off; it now sends the same removal the button sends with JavaScript.

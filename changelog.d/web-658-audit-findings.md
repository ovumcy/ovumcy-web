### Fixed

- **`PATCH /api/v1/users/current/reminders` refuses a JSON body without `reminder_lead_days`.** It
  answers `400 invalid reminder lead days`; before, it saved 0.
- **A restore no longer counts an old export's `"bbt": 0` as an adjusted day.** That value always
  meant "not measured".
- **The rate limiters count an IPv4 client once, however a trusted proxy spells its address.**
  `::ffff:203.0.113.7` and `203.0.113.7` had separate budgets when `PROXY_HEADER` names a
  single-value header.
- **A flood of failed sign-ins no longer makes every further attempt rescan the attempt table.**

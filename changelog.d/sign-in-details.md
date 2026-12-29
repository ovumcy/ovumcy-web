### Fixed

- **After `ovumcy reset-password`, the owner has to choose a password of their own.** The form took the
  password that the operator had set as the new one. It now asks for a different one, and the same
  form can be sent again. Set that password without a space at either end: with one, the same password
  without it is taken as a different one.
- A password with a NUL character, which no keyboard types, is refused where a password is set. One
  that is already in use keeps working.
- A session left unused past its limit is refused also after a server clock that ran ahead is set
  right. For this, the record of every signed-in device is kept for 30 days after the session's
  lifetime ends; before, only that of a device signed out was.
- The "back" link of the privacy page and of a refused language switch no longer opens the two-factor
  setup page, where each visit makes a new key.

### Fixed

- **Sign out on a tab left open for another account signs nobody out.** When a different account had
  signed in to the same browser since, that button ended every session of the new account. It is now
  refused with a message and a button that signs out the account signed in now. API callers:
  `DELETE /api/v1/sessions/current` answers `409` `sign out form account changed` if it carries an
  `X-Ovumcy-Day-Form-Account` header naming another account; without one it behaves as before.
- **Confirming "link this identity" links only the identity the page showed.** With two link attempts
  in one browser, the older confirmation page linked the newer identity. It now links nothing and asks
  you to start again. The confirm form carries an optional `shown_identity` field.

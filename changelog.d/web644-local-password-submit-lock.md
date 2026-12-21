### Fixed

- **The "set local password" form in Settings submits once.** A double click or a repeated Enter on an account with two-factor sign-in on could send the step-up twice: the second start found the recovery code already spent and the session moved on, so the owner was signed out. The form now locks after the first submit that passes validation, and unlocks when the page is shown again from the browser's back-forward cache.

### Fixed

- **Log out no longer says it is done when it signed nobody out.** If another tab renewed your sign-in at the
  same moment, for example by ending a device or changing the password, Log out used to show the sign-in page
  while the renewed sign-in stayed active. Now it says that nothing changed and asks you to try again; the
  second press signs out every device. `DELETE /api/v1/sessions/current` answers `409` in this case.

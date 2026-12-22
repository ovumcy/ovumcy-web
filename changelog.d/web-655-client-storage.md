### Internal

- **What the app leaves in a browser is now tested.** A browser test lists every storage key the app may
  use and checks that none holds health or account data, that sign-out leaves only preferences, and that
  going back after a sign-out shows no data, also when the server could not be reached.

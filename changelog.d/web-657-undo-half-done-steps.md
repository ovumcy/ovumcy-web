### Fixed

- **A sign-up that fails half-way no longer leaves an account behind.** If the server could not
  store the step that shows the recovery code, it answered with an error but kept the account, and
  signing up again never showed the code. Now nothing is saved, and the same address can sign up
  again.
- **A failed second step of the first setup changes nothing.** Before, the new cycle and period
  lengths could stay saved while the days of the last period were not.

### Fixed

- **Breaking (API shape): a restore sent after the sign-in has ended answers `401`, not `413`.** With a file past 256 KiB the
  page said the file was too large; now it asks the owner to sign in again. This holds for `POST /api/v1/imports/json`
  without a valid session when the declared length is at most 16 MiB. A larger file still gets `413`, and so does one past
  256 KiB sent without a declared length.

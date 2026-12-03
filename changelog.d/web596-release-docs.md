### Changed

- **`PATCH /users/current/tracking` is a full snapshot.** A tracking flag left out of the body reads `false`, it is not a no-op; an omitted `temperature_unit` reads `c` and an omitted `week_starts_on` reads `sunday` (`docs/openapi.yaml`). A client that sends only the flag it changes must send the others too.

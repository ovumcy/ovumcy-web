### Fixed

- **Two messages about keys say what is checked.** The refusal of a short `SECRET_KEY` speaks of 32 bytes, not characters. `ovumcy reencrypt-fields` no longer says only that neither key opens the fields it left alone: it also names copied or moved values, which it refuses under any key.

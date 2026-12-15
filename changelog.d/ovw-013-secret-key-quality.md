### Security
- Boot warns when `SECRET_KEY` uses fewer than 10 distinct characters or repeats a unit of under 16 characters, or when `SECRET_KEY_FILE` is readable or writable by group or others. Both are warnings, not refusals: an existing key still seals its data.

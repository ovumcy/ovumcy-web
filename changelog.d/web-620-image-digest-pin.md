### Security
- The shipped compose files, example `.env` templates and README name the runtime image as `v2.5.0@sha256:…` instead of the bare tag, so a tag moved in the registry cannot change what a restart runs. `scripts/imagepin` writes the pin after each release publishes; `scripts/readmeversion` refuses a bare tag or a mismatched digest.

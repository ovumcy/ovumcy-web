### Security

- **Image scanners and SBOM generators now see the two Alpine packages in the runtime image.** The `scratch` runtime image carries an apk database holding exactly `tzdata` and `ca-certificates`, cut from the build stage's installed database, plus the Alpine base's `os-release`, so Trivy and SBOM tools report both packages with their versions and match advisories against them. Before, the image had no package database and both were invisible to every scan; nothing else in the base image is listed, because nothing else is copied in.

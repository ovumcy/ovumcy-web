### Dependencies

- Raise the npm override floors for `minimatch` to 11.0.25 (GHSA-p9q2-3w37-w9wr, GHSA-2mvf-44v5-7m6v, GHSA-49wm-jrhm-7jr8) and for `brace-expansion` to 5.1.6, which that `minimatch` line requires; both are development-only and are in neither the image nor the browser bundles.

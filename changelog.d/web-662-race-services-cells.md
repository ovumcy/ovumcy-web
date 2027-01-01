### Internal

- **`internal/services` runs under the race detector in six parts, not four.** The package has grown, and its slowest part ran past the 20 minutes one part has on `main`. The time limit stays as it was; `scripts/racepartition` still gives every test to exactly one part.

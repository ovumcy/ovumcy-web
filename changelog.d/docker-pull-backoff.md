### Changed

- **CI image pulls from Docker Hub outlast a registry refusal.** The pull-retry step now tries five times with exponential backoff (about four minutes in all) instead of three times within thirty seconds, so a Docker Hub 429 or spurious authentication refusal of a runner no longer fails a scanner job.

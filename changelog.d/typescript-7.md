### Internal

- **E2E specs are type-checked under TypeScript 6.0.3 with strict compiler flags.** `tsconfig.json` turns on the stricter checks, the specs and their support helpers are adjusted to pass them, and a new `npm run typecheck` script runs the compiler without emitting.

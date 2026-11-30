// Writes the unminified app.js concatenation to the given path, for tools that
// must read the shipped logic as source (CodeQL). Needs no node_modules.
import { writeFileSync } from "node:fs";
import { resolve } from "node:path";
import { fileURLToPath } from "node:url";

import { appBundleSources, buildBundle } from "./build-js.mjs";

const out = process.argv[2];
if (!out) {
  console.error("usage: node scripts/concat-app-bundle.mjs <output-path>");
  process.exit(2);
}
const target = resolve(out);
process.chdir(fileURLToPath(new URL("..", import.meta.url)));
writeFileSync(target, buildBundle(appBundleSources).replace(/\r\n?/g, "\n"), "utf8");

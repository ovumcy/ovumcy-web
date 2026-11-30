// web/static/js/app.js ships minified, and its sources are IIFE fragments that
// do not parse alone, so ESLint reads the unminified concatenation in memory.
// Findings are reported against the fragment and line they came from.
import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { ESLint } from "eslint";

import { appBundleSources, buildBundle } from "./build-js.mjs";

process.chdir(fileURLToPath(new URL("..", import.meta.url)));

// buildBundle joins trimmed sources with one blank line; mirror that to map a
// bundle line back to its fragment.
function fragmentStarts(sources) {
  const starts = [];
  let line = 1;
  for (const source of sources) {
    starts.push({ source, line });
    line += readFileSync(source, "utf8").trimEnd().split(/\r\n?|\n/).length + 1;
  }
  return starts;
}

function locate(starts, line) {
  let hit = starts[0];
  for (const start of starts) {
    if (start.line <= line) hit = start;
  }
  return `${hit.source.replace(/^\.\//, "")}:${line - hit.line + 1}`;
}

const eslint = new ESLint();
const [result] = await eslint.lintText(buildBundle(appBundleSources), {
  filePath: "web/static/js/app.js"
});
const starts = fragmentStarts(appBundleSources);

for (const message of result.messages) {
  const where = message.line ? locate(starts, message.line) : "web/static/js/app.js";
  const level = message.severity === 2 ? "error" : "warning";
  console.error(`${where}:${message.column ?? 0} ${level} ${message.message} (${message.ruleId ?? "parse"})`);
}

// Same bar as lint:js (--max-warnings=0).
if (result.errorCount > 0 || result.warningCount > 0) {
  process.exit(1);
}

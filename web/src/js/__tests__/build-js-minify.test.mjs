import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";

import { minifyScript } from "../../../../scripts/build-js.mjs";

const repoRoot = fileURLToPath(new URL("../../../../", import.meta.url));

test("minifyScript does not raise ES5-style code to newer syntax", () => {
  const out = minifyScript(
    "(function(){var o={};var a=o.b!=null?o.b:1;o.c=o.c||a;window.r=o&&o.d;})();\n"
  );
  assert.doesNotMatch(out, /\?\?|\|\|=|&&=|\?\./);
});

test("minifyScript keeps the strict-mode directive", () => {
  const out = minifyScript('(function(){"use strict";window.x=1;})();\n');
  assert.match(out, /"use strict"/);
});

// script-src 'self' without 'unsafe-eval': a minifier that emitted a dynamic
// code path would break the page under CSP, not merely make it smaller.
test("the shipped app bundle carries no dynamic-code construct CSP refuses", () => {
  const bundle = readFileSync(`${repoRoot}web/static/js/app.js`, "utf8");
  assert.doesNotMatch(bundle, /\beval\s*\(|\bnew\s+Function\b|\bFunction\s*\(/);
  assert.doesNotMatch(bundle, /\bset(?:Timeout|Interval)\s*\(\s*["'`]/);
});

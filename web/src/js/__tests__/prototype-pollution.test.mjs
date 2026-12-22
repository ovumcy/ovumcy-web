// ASVS V15.3.6: no shipped script lets a value it reads become a property of
// Object.prototype. The app's own sources hold it by writing under a key that
// came from data only into an object with no prototype; the vendored htmx,
// which does merge parsed configuration into objects, holds it by skipping the
// prototype keys.

import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync, readdirSync } from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { Linter } from "eslint";
import { appBundleSources, buildBundle } from "../../../../scripts/build-js.mjs";
import { readHtmxBundle, loadDOMWithScript } from "./_helpers.mjs";

const repoRoot = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..", "..", "..", "..");
const staticScripts = path.join(repoRoot, "web", "static", "js");

// Dictionaries keyed by form field names, with the declaration that leaves
// them no prototype to reach.
const NULL_PROTOTYPE_TARGETS = new Map([
  ["selected", "var selected = Object.create(null);"],
  ["grouped.values", "var grouped = { values: Object.create(null), order: [] };"],
]);

// An UPPER_CASE name, or an element of an UPPER_CASE list, is a constant of
// the script: a header name, a tip id, a view name.
function isScriptConstant(key) {
  if (key.type === "Literal") {
    return key.value !== "__proto__";
  }
  const name = key.type === "MemberExpression" && key.computed ? key.object : key;
  return name.type === "Identifier" && /^[A-Z][A-Z0-9_]*$/.test(name.name);
}

const pollutionRule = {
  create(context) {
    const text = (node) => context.sourceCode.getText(node);
    return {
      AssignmentExpression({ left }) {
        if (left.type !== "MemberExpression" || !left.computed || isScriptConstant(left.property)) {
          return;
        }
        const declaration = NULL_PROTOTYPE_TARGETS.get(text(left.object));
        if (!declaration || !context.sourceCode.text.includes(declaration)) {
          context.report({ node: left, message: `write under a computed key: ${text(left)}` });
        }
      },
      CallExpression(node) {
        const { callee, arguments: [target, key] } = node;
        if (callee.type !== "MemberExpression" || callee.object.name !== "Object") {
          return;
        }
        const copies = ["assign", "defineProperties", "setPrototypeOf"].includes(callee.property.name) && target?.type !== "ObjectExpression";
        const defines = callee.property.name === "defineProperty" && !(key && isScriptConstant(key));
        if (copies || defines) {
          context.report({ node, message: `copy into an existing object: ${text(callee)}` });
        }
      },
      MemberExpression({ property }) {
        if (property.name === "__proto__" || property.value === "__proto__") {
          context.report({ node: property, message: "prototype access" });
        }
      },
    };
  },
};

function pollutionFindings(source) {
  return new Linter()
    .verify(source, {
      languageOptions: { ecmaVersion: "latest", sourceType: "script" },
      plugins: { asvs: { rules: { pollution: pollutionRule } } },
      rules: { "asvs/pollution": "error" },
    })
    .map((finding) => `${finding.line}: ${finding.message}`);
}

test("V15.3.6: no script of the app writes under a key taken from data into an object with a prototype", () => {
  // app.js and the bootstraps ship minified, so their sources are read.
  const sources = new Map([["app.js", buildBundle(appBundleSources.map((source) => path.join(repoRoot, source)))]]);
  for (const name of ["htmx-setup.js", "theme-bootstrap.js", "timezone-bootstrap.js"]) {
    sources.set(name, readFileSync(path.join(repoRoot, "web", "src", "js", name), "utf8"));
  }
  for (const name of readdirSync(staticScripts).filter((file) => file.endsWith(".js"))) {
    if (name !== "htmx.min.js" && !sources.has(name)) {
      sources.set(name, readFileSync(path.join(staticScripts, name), "utf8"));
    }
  }

  for (const [name, source] of sources) {
    assert.deepEqual(pollutionFindings(source), [], name);
  }
});

test("V15.3.6: the source rule sees each shape it forbids", () => {
  for (const source of [
    "target[key] = value;",
    "target[item.name] = value;",
    "var selected = {}; selected[entry[0]] = value;",
    "Object.assign(target, value);",
    "Object.defineProperty(target, key, { value: value });",
    "target.__proto__ = value;",
    "target['__proto__'].x = value;",
  ]) {
    assert.notDeepEqual(pollutionFindings(source), [], source);
  }
  assert.deepEqual(pollutionFindings("headers[HEADER_NAME] = value; Object.assign({ a: 1 }, value);"), []);
});

for (const [form, content] of [
  ["JSON", '{"__proto__":{"polluted":true},"constructor":{"prototype":{"polluted":true}},"defaultSettleDelay":7}'],
  ["short-form", "__proto__.polluted:true constructor.prototype.polluted:true defaultSettleDelay:7"],
]) {
  test(`V15.3.6: htmx merges ${form} configuration without touching Object.prototype`, async () => {
    const dom = await loadDOMWithScript(readHtmxBundle(), {
      html: `<!doctype html><html><head><meta name="htmx-config" content='${content}'></head><body></body></html>`,
    });
    try {
      const { window } = dom;
      assert.equal(window.htmx.config.defaultSettleDelay, 7, "the configuration was merged");
      assert.equal(window.eval("({}).polluted"), undefined);
      assert.equal(window.htmx.config.polluted, undefined);
    } finally {
      dom.window.close();
    }
  });
}

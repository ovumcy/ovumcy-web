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

function isNullPrototype(node) {
  return node?.type === "CallExpression" && node.callee.type === "MemberExpression" &&
    node.callee.object.name === "Object" && node.callee.property.name === "create" &&
    node.arguments.length === 1 && node.arguments[0].raw === "null";
}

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

    // Every write to the variable a name refers to at this point of the code.
    function writesTo(name) {
      let scope = context.sourceCode.getScope(name);
      while (scope && !scope.set.has(name.name)) {
        scope = scope.upper;
      }
      return scope ? scope.set.get(name.name).references.filter((reference) => reference.isWrite()) : [];
    }

    // The target is a variable, or a member of one, that only ever held a
    // dictionary with no prototype.
    function hasNoPrototype(target) {
      const member = target.type === "MemberExpression" && !target.computed ? target.property.name : "";
      const owner = member ? target.object : target;
      const writes = owner.type === "Identifier" ? writesTo(owner) : [];
      return writes.length > 0 && writes.every(({ writeExpr }) => {
        if (!member) {
          return isNullPrototype(writeExpr);
        }
        return writeExpr?.type === "ObjectExpression" &&
          writeExpr.properties.some(({ key, value }) => key?.name === member && isNullPrototype(value));
      });
    }

    function isCounter(key) {
      const writes = key.type === "Identifier" ? writesTo(key) : [];
      return writes.length > 0 && writes.every(({ writeExpr, identifier }) =>
        identifier.parent.type === "UpdateExpression" || typeof writeExpr?.value === "number");
    }

    function reachesAPrototype(node) {
      return node.computed && !isScriptConstant(node.property) && !hasNoPrototype(node.object);
    }

    function checkWrite(target) {
      if (target.type !== "MemberExpression") {
        return;
      }
      if (reachesAPrototype(target)) {
        context.report({ node: target, message: `write under a computed key: ${text(target)}` });
      }
      for (let step = target.object; step.type === "MemberExpression"; step = step.object) {
        if (reachesAPrototype(step) && !isCounter(step.property)) {
          context.report({ node: target, message: `write into whatever a computed key names: ${text(target)}` });
        }
      }
    }

    return {
      AssignmentExpression: ({ left }) => checkWrite(left),
      UpdateExpression: ({ argument }) => checkWrite(argument),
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
    "function a() { var selected = Object.create(null); } function b() { var selected = {}; selected[key] = value; }",
    "var selected = Object.create(null); selected = {}; selected[key] = value;",
    "var grouped = { values: {} }; grouped.values[key] = value;",
    "cache[name].count = 1;",
    "cache[name].inner.count = 1;",
    "cache[name].count++;",
  ]) {
    assert.notDeepEqual(pollutionFindings(source), [], source);
  }
  for (const source of [
    "headers[HEADER_NAME] = value; Object.assign({ a: 1 }, value);",
    "var selected = Object.create(null); selected[key] = value;",
    "var grouped = { values: Object.create(null) }; grouped.values[key] = value;",
    "for (var index = 0; index < rows.length; index++) { rows[index].hidden = true; }",
  ]) {
    assert.deepEqual(pollutionFindings(source), [], source);
  }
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

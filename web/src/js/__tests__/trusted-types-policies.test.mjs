// Trusted Types (WEB-575): the CSP enforces `require-trusted-types-for 'script'`
// and allows the policies "ovumcy-htmx" and "ovumcy", with no default policy and
// no 'allow-duplicates'. The app bundle creates each once; htmx gets one through
// initSecurity, the other never leaves the app's own HTML parser.

import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync, readdirSync } from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { readAppBundle, loadDOMWithScript } from "./_helpers.mjs";

const APP_BUNDLE = readAppBundle();
const here = path.dirname(fileURLToPath(import.meta.url));
const repoRoot = path.resolve(here, "..", "..", "..", "..");
const BLANK = "<!doctype html><html><head></head><body></body></html>";

class FakeTrustedHTML {
  constructor(value) {
    this.value = value;
  }
  toString() {
    return this.value;
  }
}

function fakeTrustedTypes({ refuse = false } = {}) {
  const created = [];
  return {
    created,
    api: {
      createPolicy(name, rules) {
        if (refuse) {
          throw new TypeError(`Policy "${name}" disallowed.`);
        }
        const policy = { name, htmlCalls: 0 };
        policy.createHTML = (input) => {
          policy.htmlCalls += 1;
          return new FakeTrustedHTML(rules.createHTML(input));
        };
        if (rules.createScript) {
          policy.createScript = (input) => rules.createScript(input);
        }
        created.push(policy);
        return policy;
      },
    },
  };
}

async function bootApp(options) {
  const trustedTypes = fakeTrustedTypes(options);
  const registered = {};
  const dom = await loadDOMWithScript(APP_BUNDLE, {
    html: BLANK,
    beforeRun(window) {
      window.trustedTypes = trustedTypes.api;
      window.htmx = {
        config: {},
        registerExtension(name, extension) {
          registered[name] = extension;
        },
      };
    },
  });
  let secured;
  registered["ovumcy-no-eval"].init({
    initSecurity(...args) {
      secured = args;
    },
  });
  return { dom, created: trustedTypes.created, secured };
}

function cspTrustedTypesNames() {
  const server = readFileSync(path.join(repoRoot, "cmd", "ovumcy", "server.go"), "utf8");
  const policy = server.match(/contentSecurityPolicyDefault\s*=\s*"([^"]+)"/)[1];
  const directives = new Map(
    policy.split(";").map((part) => part.trim().split(/\s+/)).map(([name, ...values]) => [name, values])
  );
  return { directives };
}

test("the app creates exactly the CSP's two policies, once each", async () => {
  const { dom, created } = await bootApp();
  try {
    const names = created.map((policy) => policy.name).sort();
    assert.deepEqual(names, ["ovumcy", "ovumcy-htmx"]);
    const { directives } = cspTrustedTypesNames();
    assert.deepEqual(directives.get("require-trusted-types-for"), ["'script'"]);
    assert.deepEqual([...directives.get("trusted-types")].sort(), names);
  } finally {
    dom.window.close();
  }
});

test("htmx gets ovumcy-htmx: HTML passes through, a script is refused", async () => {
  const { dom, created, secured } = await bootApp();
  try {
    const htmxPolicy = created.find((policy) => policy.name === "ovumcy-htmx");
    assert.equal(secured[0], htmxPolicy);
    assert.equal(String(htmxPolicy.createHTML("<p>answer</p>")), "<p>answer</p>");
    assert.throws(() => htmxPolicy.createScript("alert(1)"), /script execution is disabled/);
    assert.throws(() => htmxPolicy.createScript(""), /script execution is disabled/);
  } finally {
    dom.window.close();
  }
});

test("the app's HTML parser reads through ovumcy and is published read-only", async () => {
  const { dom, created } = await bootApp();
  try {
    const own = created.find((policy) => policy.name === "ovumcy");
    assert.equal(own.createScript, undefined);
    const parse = dom.window.ovumcyParseHTMLDocument;
    const doc = parse('<html><head><meta name="csrf-token" content="abc"></head><body></body></html>');
    assert.equal(own.htmlCalls, 1);
    assert.equal(doc.querySelector('meta[name="csrf-token"]').getAttribute("content"), "abc");
    assert.throws(() => {
      dom.window.ovumcyParseHTMLDocument = () => null;
    }, /read only/);
    assert.equal(dom.window.ovumcyParseHTMLDocument, parse);
  } finally {
    dom.window.close();
  }
});

test("a policy the CSP refuses leaves htmx without one and the app still boots", async () => {
  const { dom, created, secured } = await bootApp({ refuse: true });
  try {
    assert.equal(created.length, 0);
    assert.equal(secured[0], null);
    assert.equal(typeof secured[1], "function");
  } finally {
    dom.window.close();
  }
});

test("no client source parses HTML outside parseHTMLDocument", () => {
  const roots = ["web/src/js/app", "web/src/js/settings-import"].map((dir) => path.join(repoRoot, dir));
  const offenders = [];
  for (const dir of roots) {
    for (const file of readdirSync(dir)) {
      const source = readFileSync(path.join(dir, file), "utf8");
      const hits = source.match(/parseFromString|parseHTMLUnsafe|createContextualFragment|setHTMLUnsafe/g) || [];
      const allowed = file === "00-core.js" ? 1 : 0;
      if (hits.length !== allowed) {
        offenders.push(`${file}: ${hits.length}`);
      }
    }
  }
  assert.deepEqual(offenders, []);
});

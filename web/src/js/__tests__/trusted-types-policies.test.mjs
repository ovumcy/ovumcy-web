// Trusted Types (WEB-575): the CSP enforces `require-trusted-types-for 'script'`
// and allows the policies "ovumcy-htmx" and "ovumcy", with no default policy and
// no 'allow-duplicates'. htmx-setup.js and the app bundle create one each; htmx gets one through
// initSecurity, the other never leaves the app's own HTML parser.

import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync, readdirSync } from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { readAppBundle, readHtmxBundle, readHtmxSetup, loadDOMWithScript } from "./_helpers.mjs";

const APP_BUNDLE = readAppBundle();
const here = path.dirname(fileURLToPath(import.meta.url));
const repoRoot = path.resolve(here, "..", "..", "..", "..");
const HTMX_BUNDLE = readHtmxBundle();
const HTMX_SETUP = readHtmxSetup();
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

// What `require-trusted-types-for 'script'` does to DOMParser: a plain string is refused.
function enforceTrustedHTML(window) {
  const parse = window.DOMParser.prototype.parseFromString;
  window.DOMParser.prototype.parseFromString = function (input, type) {
    if (!(input instanceof FakeTrustedHTML)) {
      throw new window.TypeError("This document requires 'TrustedHTML' assignment.");
    }
    return parse.call(this, String(input), type);
  };
}

async function bootApp(options = {}) {
  const trustedTypes = fakeTrustedTypes(options);
  const registered = {};
  const dom = await loadDOMWithScript(`${HTMX_SETUP}\n;${APP_BUNDLE}`, {
    html: BLANK,
    beforeRun(window) {
      window.trustedTypes = trustedTypes.api;
      enforceTrustedHTML(window);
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

function cspDirectives() {
  const server = readFileSync(path.join(repoRoot, "cmd", "ovumcy", "server.go"), "utf8");
  const policy = server.match(/contentSecurityPolicyDefault\s*=\s*"([^"]+)"/)[1];
  return new Map(policy.split(";").map((part) => part.trim().split(/\s+/)).map(([name, ...values]) => [name, values]));
}

test("the client creates exactly the CSP's two policies, once each", async () => {
  const { dom, created } = await bootApp();
  try {
    const names = created.map((policy) => policy.name).sort();
    assert.deepEqual(names, ["ovumcy", "ovumcy-htmx"]);
    const directives = cspDirectives();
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

test("ovumcy-htmx refuses an answer that declares a shadow root", async () => {
  const { dom, created } = await bootApp();
  try {
    const htmxPolicy = created.find((policy) => policy.name === "ovumcy-htmx");
    for (const answer of [
      '<div><template shadowrootmode="open"><p>x</p></template></div>',
      "<TEMPLATE ShadowRootMode=closed></TEMPLATE>",
      "<template shadowroot=open></template>",
      '<template\nclass="a" shadowrootmode="open"></template>',
      '<template title="a>b" shadowrootmode="open"></template>',
      "<template/shadowrootmode=open></template>",
      '<template shadowrootdelegatesfocus shadowrootmode="open"></template>',
      '<template id="a"shadowrootmode=open></template>',
      '<template a=x"y shadowrootmode=open></template>',
      "<template ' shadowrootmode=open></template>",
      '<template a"b shadowrootmode=open></template>',
      '<template =x shadowrootmode=open></template>',
      '<!-- <template a=" --> <template shadowrootmode=open> <p title="x">',
      "<p title=\"<template a='\"><template shadowrootmode=open><i title='x'>",
      // WEB-601 D3: a real one behind an unquoted value or a comment-like
      // quoted value, and one nested in another template's content.
      "<p a=<template><template/shadowrootmode=open></template>",
      '<template a="<!--"><template/shadowrootmode=open></template></template>',
      "<template a=x<template><template/shadowrootmode=open></template></template>",
      "<template><template><template shadowrootmode=closed></template></template></template>",
      "<table><tr><td><template shadowrootmode=open></template></td></tr></table>"
    ]) {
      assert.throws(() => htmxPolicy.createHTML(answer), /declarative shadow roots are disabled/, answer);
    }
    for (const answer of [
      '<template id="row"><p>shadowrootmode</p></template>',
      '<template data-x="shadowrootmode"></template>',
      "<p>&lt;template shadowrootmode=open&gt;</p>",
      '<templates shadowrootmode="open"></templates>',
      // EOF inside the tag: the parser drops it, so no template is built.
      '<template title="never closed shadowrootmode=open>',
      '<template a="<template/shadowrootmode=open>"></template>',
      "<!-- <template shadowrootmode=open> -->",
      "<textarea><template shadowrootmode=open></textarea>",
      "<svg><template shadowrootmode=open></template></svg>"
    ]) {
      assert.equal(String(htmxPolicy.createHTML(answer)), answer);
    }
    const started = Date.now();
    htmxPolicy.createHTML("<template a=b ".repeat(50000));
    assert.ok(Date.now() - started < 1000, "the scan stays linear on unclosed template tags");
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

test("a policy the CSP refuses fails closed: no parse, htmx still refuses scripts", async () => {
  const { dom, created, secured } = await bootApp({ refuse: true });
  try {
    assert.equal(created.length, 0);
    assert.throws(() => dom.window.ovumcyParseHTMLDocument("<p>x</p>"), /requires 'TrustedHTML'/);
    assert.throws(() => secured[0].createScript(""), /script execution is disabled/);
    assert.equal(typeof secured[1], "function");
  } finally {
    dom.window.close();
  }
});

test("real htmx swaps an answer through ovumcy-htmx and refuses one carrying a script", async () => {
  const trustedTypes = fakeTrustedTypes();
  const dom = await loadDOMWithScript(`${HTMX_BUNDLE}\n;${APP_BUNDLE}`, {
    html: '<!doctype html><html><head></head><body><div id="t"><p>old</p></div></body></html>',
    beforeRun(window) {
      window.trustedTypes = trustedTypes.api;
      // htmx 4 calls XPathExpression.evaluate(node) with no result type, which
      // browsers default to ANY_TYPE and jsdom refuses.
      const evaluate = window.XPathExpression.prototype.evaluate;
      window.XPathExpression.prototype.evaluate = function (node, type = 0, result = null) {
        return evaluate.call(this, node, type, result);
      };
    },
  });
  try {
    const { htmx, document } = dom.window;
    const target = document.getElementById("t");
    const htmxPolicy = trustedTypes.created.find((policy) => policy.name === "ovumcy-htmx");

    await htmx.swap({ target, sourceElement: target, text: "<p>new</p>", swap: "innerHTML" });
    assert.equal(target.innerHTML, "<p>new</p>");
    const swapsParsed = htmxPolicy.htmlCalls;
    assert.ok(swapsParsed >= 1, "htmx parsed the answer through ovumcy-htmx");

    let refused = null;
    try {
      await htmx.swap({ target, sourceElement: target, text: '<p>x</p><script src="/static/js/x.js"></script>', swap: "innerHTML" });
    } catch (error) {
      refused = error;
    }
    assert.match(String(refused && refused.message), /script execution is disabled/);
    assert.equal(target.innerHTML, "<p>new</p>");
    assert.equal(document.querySelector("script"), null);
  } finally {
    dom.window.close();
  }
});

// Every shipped client source; htmx.min.js is vendored and covered above.
function clientSources() {
  const files = [];
  const walk = (dir) => {
    for (const entry of readdirSync(dir, { withFileTypes: true })) {
      const full = path.join(dir, entry.name);
      if (entry.isDirectory()) {
        if (entry.name !== "__tests__") {
          walk(full);
        }
      } else if (entry.name.endsWith(".js")) {
        files.push(full);
      }
    }
  };
  walk(path.join(repoRoot, "web", "src", "js"));
  files.push(path.join(repoRoot, "web", "static", "js", "chart-lite.js"));
  return files;
}

test("no client source writes or parses an HTML string outside parseHTMLDocument", () => {
  const sink = /\.(?:innerHTML|outerHTML)\s*\+?=(?!=)|insertAdjacentHTML|document\.write|srcdoc|parseFromString|parseHTMLUnsafe|createContextualFragment|setHTMLUnsafe/g;
  const core = path.join(repoRoot, "web", "src", "js", "app", "00-core.js");
  const htmxSetup = path.join(repoRoot, "web", "src", "js", "htmx-setup.js");
  const offenders = [];
  for (const file of clientSources()) {
    const code = readFileSync(file, "utf8").replace(/\/\*[\s\S]*?\*\/|^\s*\/\/.*$/gm, "");
    const hits = code.match(sink) || [];
    // htmx-setup.js runs before app.js can publish parseHTMLDocument, so its
    // shadow-root probe parses once, through its own ovumcy-htmx policy.
    const allowed = file === core || file === htmxSetup ? ["parseFromString"] : [];
    if (hits.join() !== allowed.join()) {
      offenders.push(`${path.relative(repoRoot, file)}: ${hits.join(", ")}`);
    }
  }
  assert.deepEqual(offenders, []);
});

// Shared jsdom bootstrapping helpers for the Ovumcy client-side unit tests.
//
// The production JS is a series of concatenated IIFEs (see scripts/build-js.mjs),
// so its internal functions are closure-scoped and cannot be imported
// directly. The tests below load the bundle into a fresh jsdom window and
// exercise the public behaviour: HTMX events fired on document.body, DOM
// mutations on test fixtures, and side effects on `document.cookie` or
// `navigator.clipboard`. This way the tests cover the same code path that
// runs in the browser, with no need to modify production sources.

import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import path from "node:path";
import { afterEach } from "node:test";
import { JSDOM, VirtualConsole } from "jsdom";

const here = path.dirname(fileURLToPath(import.meta.url));
const repoRoot = path.resolve(here, "..", "..", "..", "..");

// jsdom emulator limits we accept as environment noise rather than a test or
// product defect. Keyed on the EXACT message jsdom's virtual console reports
// (VirtualConsole "jsdomError" event) — never a regex or prefix match, so a
// message this suite has not seen before (potentially a real, newly-reachable
// "not implemented" surface) is never silently swallowed by a broad pattern.
// Add an entry here only with a one-line reason; everything else fails the
// test that produced it.
export const ALLOWED_JSDOM_ERROR_MESSAGES = new Map([
  [
    "Not implemented: HTMLFormElement's requestSubmit() method",
    "jsdom has no requestSubmit() implementation (tracked upstream, jsdom/jsdom#3542); " +
      "production's retry path calls it and jsdom's own fallback still dispatches the " +
      "submit event the suite asserts on, so this is an emulator gap, not a product defect.",
  ],
]);

// jsdom also reports a real thrown exception (from an event handler or a
// timer callback) as a "jsdomError" whose message is the wrapped exception —
// e.g. `Uncaught [Error: boom]`. That is a duplicate of the same failure the
// window "error" listener below already records with the original message
// and stack, so it is not collected a second time here.
const JSDOM_ERROR_ECHO_PREFIX = "Uncaught ";

// Exact-string match only — see the allowlist comment above. Exported so the
// harness self-test can pin the "one word off still fails" contract directly
// against the matcher, without needing to coax jsdom into emitting a second
// real "Not implemented" message.
export function isAllowedJsdomErrorMessage(message) {
  return ALLOWED_JSDOM_ERROR_MESSAGES.has(message);
}

// Every dom created by loadDOMWithScript is tracked here until it is
// finalized — either by an explicit dom.window.close() call, or by the
// afterEach hook below when the test that created it ends without ever
// calling close(). `finalizeDomEntry` is the single path both routes use, so
// an explicit close() followed by the automatic afterEach sweep checks and
// reports exactly once, never twice.
let pendingDomEntries = [];

function finalizeDomEntry(entry) {
  if (entry.finalized) {
    return;
  }
  entry.finalized = true;
  entry.originalClose();
  if (entry.unhandled.length === 0) {
    return;
  }
  const summary = entry.unhandled
    .map((item, index) => `  ${index + 1}. [${item.source}] ${item.message}`)
    .join("\n");
  throw new Error(
    `loadDOMWithScript: ${entry.unhandled.length} unhandled jsdom/window error(s) surfaced during this test:\n${summary}`
  );
}

// Registered once per test file (module-scope, run at import time), this
// applies to every top-level test in the file: node:test attributes a
// failure thrown here to the test that just finished, exactly like an
// explicit assertion inside it would. A test that forgets dom.window.close()
// — or creates several doms and closes only some — still gets checked.
afterEach(() => {
  const entries = pendingDomEntries;
  pendingDomEntries = [];
  const errors = [];
  for (const entry of entries) {
    try {
      finalizeDomEntry(entry);
    } catch (error) {
      errors.push(error);
    }
  }
  if (errors.length === 1) {
    throw errors[0];
  }
  if (errors.length > 1) {
    throw new Error(errors.map((error) => error.message).join("\n\n"));
  }
});

export function readAppBundle() {
  return readFileSync(path.join(repoRoot, "web", "static", "js", "app.js"), "utf8");
}

// The setup source on its own; the shipped htmx bundle ends with it minified.
export function readHtmxSetup() {
  return readFileSync(path.join(repoRoot, "web", "src", "js", "htmx-setup.js"), "utf8");
}

export function readHtmxBundle() {
  return readFileSync(path.join(repoRoot, "web", "static", "js", "htmx.min.js"), "utf8");
}

export function readSettingsExportBundle() {
  return readFileSync(path.join(repoRoot, "web", "static", "js", "settings-export.js"), "utf8");
}

export function readChartLite() {
  return readFileSync(path.join(repoRoot, "web", "static", "js", "chart-lite.js"), "utf8");
}

export function readTimezoneBootstrap() {
  return readFileSync(path.join(repoRoot, "web", "src", "js", "timezone-bootstrap.js"), "utf8");
}

// A test's fetch stands for the Ovumcy server, whose API answers carry this
// mark. An answer with `foreign: true` comes from something in front of it.
const ANSWER_MARK = "X-Ovumcy-Answer";

function markAnswer(answer) {
  if (!answer || answer.foreign) {
    return answer;
  }
  const headers = answer.headers;
  Object.defineProperty(answer, "headers", {
    configurable: true,
    value: {
      get: (name) => (name === ANSWER_MARK ? "1" : headers && headers.get ? headers.get(name) : null),
    },
  });
  return answer;
}

function markFetchAnswers(window) {
  let served = window.fetch;
  Object.defineProperty(window, "fetch", {
    configurable: true,
    get: () =>
      typeof served === "function" ? (...args) => Promise.resolve(served.apply(window, args)).then(markAnswer) : served,
    set: (next) => {
      served = next;
    },
  });
}

// loadDOMWithScript spins up a fresh jsdom window, evaluates the supplied
// script source inside it, waits for `load` so any DOMContentLoaded
// listeners installed by the bundle have a chance to run, and returns the
// window for the test to interact with.
//
// Any error jsdom surfaces from inside the window — an exception thrown by
// an event handler or a timer callback, reported through the window "error"
// event and/or jsdom's virtual console — is recorded and, unless its exact
// message is allow-listed above, fails the test that created this dom and
// names it. This is checked automatically at test end via the afterEach
// hook above, so it applies with no per-test opt-in — a test that forgets to
// call dom.window.close() (or closes only some of several doms it created)
// is still checked. An explicit dom.window.close() call still works and
// still runs the check immediately, without waiting for the test to end.
//
// An unhandled promise REJECTION inside jsdom-evaluated script is not routed
// through this mechanism: jsdom does not implement window "unhandledrejection"
// dispatch (nothing in jsdom/lib/jsdom/browser/Window.js wires it up), but the
// rejection still reaches Node's own realm — jsdom evaluates scripts in a real
// V8 context via `vm`, so an unhandled rejection there is an unhandled
// rejection as far as Node and `node --test` are concerned, and already fails
// the current (or, if the test already returned, the whole) test file without
// any help from this harness.
export async function loadDOMWithScript(scriptSource, { html, url, beforeRun } = {}) {
  const unhandled = [];

  const virtualConsole = new VirtualConsole();
  // Keep forwarding console.log/warn/error/etc. (including jsdomError) to the
  // real console so test output looks the same as before this change.
  virtualConsole.forwardTo(console);
  virtualConsole.on("jsdomError", (error) => {
    if (error.message.startsWith(JSDOM_ERROR_ECHO_PREFIX)) {
      return;
    }
    if (isAllowedJsdomErrorMessage(error.message)) {
      return;
    }
    unhandled.push({ source: "jsdom virtual console", message: error.message, stack: error.stack });
  });

  const dom = new JSDOM(html ?? "<!doctype html><html><head></head><body></body></html>", {
    url: url ?? "https://ovumcy.test/",
    runScripts: "outside-only",
    pretendToBeVisual: true,
    virtualConsole,
  });

  dom.window.addEventListener("error", (windowErrorEvent) => {
    const message =
      windowErrorEvent.message ||
      (windowErrorEvent.error && windowErrorEvent.error.message) ||
      "unknown window error";
    if (isAllowedJsdomErrorMessage(message)) {
      return;
    }
    unhandled.push({
      source: "window error event",
      message,
      stack: windowErrorEvent.error && windowErrorEvent.error.stack,
    });
  });

  markFetchAnswers(dom.window);
  if (typeof beforeRun === "function") {
    beforeRun(dom.window);
  }

  // jsdom dispatches its own (trusted) DOMContentLoaded after the synchronous
  // one below, which would run every bundle initialiser twice where a browser
  // runs it once. The synchronous dispatch stands in for it, so jsdom's is
  // dropped; a test that re-dispatches the event to model a reload still can.
  dom.window.addEventListener(
    "DOMContentLoaded",
    (event) => {
      if (event.isTrusted) {
        event.stopImmediatePropagation();
      }
    },
    true
  );

  // jsdom 31 returns the document already "interactive", so onDocumentReady
  // would run initialisers inline and register no DOMContentLoaded listener
  // for a test's re-dispatch (a modelled reload) to reach. The bundle is
  // evaluated as a parser-inserted script runs: while the document is loading.
  Object.defineProperty(dom.window.document, "readyState", { configurable: true, get: () => "loading" });
  try {
    // Eval the script in the jsdom realm so it sees jsdom's document/window.
    dom.window.eval(scriptSource);
  } finally {
    delete dom.window.document.readyState;
  }

  // Fire DOMContentLoaded synchronously — many bundle pieces gate their
  // initialisation on it.
  const event = new dom.window.Event("DOMContentLoaded", { bubbles: true, cancelable: true });
  dom.window.document.dispatchEvent(event);

  const entry = { unhandled, finalized: false, originalClose: dom.window.close.bind(dom.window) };
  pendingDomEntries.push(entry);

  dom.window.close = function assertNoUnhandledErrorsThenClose() {
    finalizeDomEntry(entry);
  };

  return dom;
}

// An htmx 4 event detail: the request context (`ctx`) the app's listeners
// read through htmxDetail() in web/src/js/app/05-htmx-events.js. The fields
// are the htmx 2 ones the tests were written with: `xhr` is
// {status, responseText, getResponseHeader}; `successful` without an `xhr`
// stands for a 200 (true) or a request that got no answer (false).
export function htmx4Detail(fields = {}) {
  const { elt = null, target = null, xhr = null, successful, swap = "innerHTML", question, issueRequest, request = {} } = fields;
  const ctx = {
    sourceElement: elt,
    target,
    swap,
    confirm: question,
    status: "issuing",
    request: { headers: {}, ...request },
  };
  const answer = xhr || (successful === true ? { status: 200, responseText: "" } : null);
  if (answer) {
    const status = answer.status ?? (successful === false ? 500 : 200);
    ctx.status = "response received";
    ctx.response = {
      status,
      headers: {
        get: (name) => (typeof answer.getResponseHeader === "function" ? answer.getResponseHeader(name) : null),
      },
    };
    ctx.text = answer.responseText ?? "";
  } else if (successful === false) {
    ctx.status = "error: TypeError: Failed to fetch";
  }
  const detail = { ctx };
  if (issueRequest) {
    detail.issueRequest = issueRequest;
  }
  return detail;
}

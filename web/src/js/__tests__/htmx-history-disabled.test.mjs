// htmx keeps page snapshots in localStorage for its history cache, which would
// leave rendered health data on the device after sign-out (WEB-563). The
// htmx setup turns history off before any swap can take a snapshot.

import test from "node:test";
import assert from "node:assert/strict";
import { readHtmxSetup, loadDOMWithScript } from "./_helpers.mjs";

const HTMX_SETUP = readHtmxSetup();

test("the htmx setup turns htmx history off and quiets the compat extension", async () => {
  let config;
  const dom = await loadDOMWithScript(HTMX_SETUP, {
    html: "<!doctype html><html><head></head><body></body></html>",
    beforeRun(window) {
      config = { history: true };
      window.htmx = { config };
    },
  });
  try {
    assert.equal(config.history, false);
    assert.equal(config.compat.suppressInheritanceLogs, true);
    assert.equal(config.compat.doNotTriggerOldEvents, true);
  } finally {
    dom.window.close();
  }
});

test("the htmx setup registers an extension that makes htmx code evaluation throw", async () => {
  const registered = {};
  const dom = await loadDOMWithScript(HTMX_SETUP, {
    html: "<!doctype html><html><head></head><body></body></html>",
    beforeRun(window) {
      window.htmx = {
        config: {},
        registerExtension(name, extension) {
          registered[name] = extension;
        },
      };
    },
  });
  try {
    const extension = registered["ovumcy-no-eval"];
    assert.ok(extension, "the no-eval extension is registered");
    let secured;
    extension.init({
      initSecurity(...args) {
        secured = args;
      },
    });
    // No Trusted Types in jsdom: htmx gets the policy's rules as a plain object.
    assert.equal(secured[0].createHTML("<p>x</p>"), "<p>x</p>");
    assert.throws(() => secured[0].createScript(""), /script execution is disabled/);
    for (const refuse of [secured[1], secured[2]]) {
      assert.equal(typeof refuse, "function");
      assert.throws(() => refuse("alert(1)"), /evaluation is disabled/);
      assert.throws(() => new refuse("alert(1)"), /evaluation is disabled/);
    }
  } finally {
    dom.window.close();
  }
});

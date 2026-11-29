// htmx keeps page snapshots in localStorage for its history cache, which would
// leave rendered health data on the device after sign-out (WEB-563). The
// bootstrap turns history off before any swap can take a snapshot.

import test from "node:test";
import assert from "node:assert/strict";
import { readAppBundle, loadDOMWithScript } from "./_helpers.mjs";

const APP_BUNDLE = readAppBundle();

test("the bootstrap disables htmx history and its localStorage cache, and keeps eval off", async () => {
  let config;
  const dom = await loadDOMWithScript(APP_BUNDLE, {
    html: "<!doctype html><html><head></head><body></body></html>",
    beforeRun(window) {
      config = { allowEval: true, historyEnabled: true, historyCacheSize: 10 };
      window.htmx = { config };
    },
  });
  try {
    assert.equal(config.historyEnabled, false);
    assert.equal(config.historyCacheSize, 0);
    assert.equal(config.allowEval, false);
  } finally {
    dom.window.close();
  }
});

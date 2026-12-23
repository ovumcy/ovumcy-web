// Ending one device replaces this browser's own session (ASVS V7.2.4). A second
// native submit, from the same form or another device's, would arrive on the
// session the first one ended and sign the person out, so the shipped bundle
// lets one through until the page is shown again.

import test from "node:test";
import assert from "node:assert/strict";
import { readAppBundle, loadDOMWithScript } from "./_helpers.mjs";

const APP_BUNDLE = readAppBundle();

const PAGE = `<!doctype html><html><head></head><body>
  <section data-settings-sessions>
    <form id="device-a" action="/api/v1/users/current/sessions/a" method="post"><button type="submit">Sign out</button></form>
    <form id="device-b" action="/api/v1/users/current/sessions/b" method="post"><button type="submit">Sign out</button></form>
  </section>
  <form id="elsewhere" action="/api/v1/users/current/profile" method="post"><button type="submit">Save</button></form>
</body></html>`;

function submitIsRefused(window, id) {
  const event = new window.Event("submit", { bubbles: true, cancelable: true });
  window.document.getElementById(id).dispatchEvent(event);
  return event.defaultPrevented;
}

test("one device sign-out goes through until the page is shown again", async () => {
  const dom = await loadDOMWithScript(APP_BUNDLE, { html: PAGE });
  try {
    assert.equal(submitIsRefused(dom.window, "device-a"), false, "the first sign-out must go through");
    assert.equal(submitIsRefused(dom.window, "device-a"), true, "a double click must be refused");
    assert.equal(submitIsRefused(dom.window, "device-b"), true, "another device's form carries the same session");
    assert.equal(submitIsRefused(dom.window, "elsewhere"), false, "a form outside the section is not locked");

    dom.window.dispatchEvent(new dom.window.Event("pageshow"));
    assert.equal(submitIsRefused(dom.window, "device-b"), false, "a page shown again must accept a sign-out");
  } finally {
    dom.window.close();
  }
});

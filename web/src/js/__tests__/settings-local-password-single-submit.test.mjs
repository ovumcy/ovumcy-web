// The local-password step-up is a native form post. A second submit (a double
// click, Enter twice) would start a second step-up after the first already spent
// the recovery code, so the shipped bundle lets one valid submit through and
// refuses the rest until the page is shown again. A submit validation refused
// must not lock the form.

import test from "node:test";
import assert from "node:assert/strict";
import { readAppBundle, loadDOMWithScript } from "./_helpers.mjs";

const APP_BUNDLE = readAppBundle();

const PAGE = `<!doctype html><html><head></head><body>
  <form id="settings-change-password-form" action="/api/v1/users/current/password/step-up" method="post" novalidate
    data-required-message="Required" data-password-mismatch-message="Mismatch" data-weak-password-message="Weak">
    <input type="password" id="settings-new-password" name="password" required value="">
    <input type="password" id="settings-confirm-password" name="confirm_password" required value="">
    <div id="settings-change-password-status"></div>
    <button type="submit">Save</button>
  </form>
</body></html>`;

function submit(window) {
  const form = window.document.getElementById("settings-change-password-form");
  const event = new window.Event("submit", { bubbles: true, cancelable: true });
  form.dispatchEvent(event);
  return event.defaultPrevented;
}

function fill(window, value, confirm) {
  window.document.getElementById("settings-new-password").value = value;
  window.document.getElementById("settings-confirm-password").value = confirm;
}

test("only the first valid submit goes through until the page is shown again", async () => {
  const dom = await loadDOMWithScript(APP_BUNDLE, { html: PAGE });
  try {
    fill(dom.window, "Correct-Horse-Battery-9", "Correct-Horse-Battery-9");
    assert.equal(submit(dom.window), false, "the first valid submit must go through");
    assert.equal(submit(dom.window), true, "a second submit must be refused");

    dom.window.dispatchEvent(new dom.window.Event("pageshow"));
    assert.equal(submit(dom.window), false, "a page shown again must accept a submit");
  } finally {
    dom.window.close();
  }
});

test("a submit validation refused does not lock the form", async () => {
  const dom = await loadDOMWithScript(APP_BUNDLE, { html: PAGE });
  try {
    fill(dom.window, "Correct-Horse-Battery-9", "Different-Horse-Battery-9");
    assert.equal(submit(dom.window), true, "a mismatched pair must be refused by validation");

    fill(dom.window, "Correct-Horse-Battery-9", "Correct-Horse-Battery-9");
    assert.equal(submit(dom.window), false, "the corrected submit must still go through");
  } finally {
    dom.window.close();
  }
});

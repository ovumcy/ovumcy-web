// The length item of the password checklist counts what the server counts:
// spaces at either end do not make a short password long enough, spaces inside
// it do count.

import test from "node:test";
import assert from "node:assert/strict";
import { readAppBundle, loadDOMWithScript } from "./_helpers.mjs";

const APP_BUNDLE = readAppBundle();

const PAGE = `<!doctype html><html><head></head><body>
  <form id="register-form" action="/api/v1/users" method="post" novalidate
    data-required-message="Required" data-password-mismatch-message="Mismatch" data-weak-password-message="Weak">
    <input type="password" id="register-password" name="password" required value="">
    <input type="password" id="register-confirm-password" name="confirm_password" required value="">
    <div data-password-guidance>
      <span data-password-rule-item="length" data-met="false"><span data-password-rule-icon></span></span>
    </div>
    <div id="register-client-status"></div>
    <button type="submit">Sign up</button>
  </form>
</body></html>`;

test("padding at either end does not meet the length item", async () => {
  const dom = await loadDOMWithScript(APP_BUNDLE, { html: PAGE });
  try {
    const { document, Event } = dom.window;
    const field = document.getElementById("register-password");
    const confirm = document.getElementById("register-confirm-password");
    const item = document.querySelector("[data-password-rule-item]");
    const enter = (value) => {
      field.value = value;
      confirm.value = value;
      field.dispatchEvent(new Event("input", { bubbles: true }));
      const submit = new Event("submit", { bubbles: true, cancelable: true });
      document.getElementById("register-form").dispatchEvent(submit);
      return { met: item.getAttribute("data-met"), refused: submit.defaultPrevented };
    };

    assert.deepEqual(enter("  123456  "), { met: "false", refused: true });
    assert.deepEqual(enter("ab cd ef"), { met: "true", refused: false });
  } finally {
    dom.window.close();
  }
});

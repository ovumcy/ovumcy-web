// The confirm modal is one dialog shared by every confirm on the page. A
// confirm requested while another is open must not take the open one's place:
// a clear-data pre-check that resolves while the leave-without-saving dialog is
// up would otherwise swap the wipe question in under the pointer, and the click
// meant for "Leave without saving" would accept the wipe. The open dialog keeps
// its question and its answer; the late request is refused (resolves false).

import test from "node:test";
import assert from "node:assert/strict";

import { loadDOMWithScript, readAppBundle } from "./_helpers.mjs";

const APP_BUNDLE = readAppBundle();

const PAGE = `<!doctype html>
<html lang="en"><head><meta name="csrf-token" content="test-token"></head>
<body data-confirm-cancel="Cancel" data-confirm-delete="Delete">
  <form
    action="/api/v1/users/current/data-wipe"
    method="post"
    data-clear-data-verify-form
    data-clear-data-status-target="#settings-clear-data-status"
    data-clear-data-validate-action="/api/v1/users/current/data-wipe/validate"
    data-clear-data-confirm-message="Clear all data?"
    data-clear-data-confirm-accept="Clear all data">
    <input type="password" id="settings-clear-data-password" name="password" value="right">
    <button type="submit">Clear all data</button>
  </form>
  <div id="settings-clear-data-status"></div>
  <div id="confirm-modal" class="hidden" role="dialog" aria-modal="true" aria-hidden="true">
    <p id="confirm-modal-message"></p>
    <button id="confirm-modal-cancel" type="button"></button>
    <button id="confirm-modal-accept" type="button"></button>
  </div>
</body></html>`;

async function settle(window) {
  for (let turn = 0; turn < 5; turn += 1) {
    await new Promise((resolve) => window.setTimeout(resolve, 0));
  }
}

async function loadWithDeferredPrecheck() {
  let resolvePrecheck;
  const dom = await loadDOMWithScript(APP_BUNDLE, {
    html: PAGE,
    beforeRun(window) {
      window.fetch = () =>
        new Promise((resolve) => {
          resolvePrecheck = () => resolve({ ok: true, status: 200, json: () => Promise.resolve({ ok: true }) });
        });
    },
  });
  const { document } = dom.window;
  const form = document.querySelector("form[data-clear-data-verify-form]");
  const wipes = [];
  form.requestSubmit = () => wipes.push("requestSubmit");
  form.submit = () => wipes.push("submit");
  return { dom, document, form, wipes, resolvePrecheck: () => resolvePrecheck() };
}

test("a clear-data pre-check resolving under the leave dialog does not put the wipe confirm in its place", async () => {
  const { dom, document, form, wipes, resolvePrecheck } = await loadWithDeferredPrecheck();
  const { window } = dom;

  form.dispatchEvent(new window.Event("submit", { bubbles: true, cancelable: true }));
  let leaveAnswer;
  window.__ovumcyOpenConfirm("Leave without saving?", "Leave without saving", "Stay").then((accepted) => {
    leaveAnswer = accepted;
  });
  resolvePrecheck();
  await settle(window);

  assert.equal(document.getElementById("confirm-modal-message").textContent, "Leave without saving?");
  assert.equal(document.getElementById("confirm-modal-accept").textContent, "Leave without saving");
  assert.equal(leaveAnswer, undefined, "the open leave dialog is still waiting for its answer");

  document.getElementById("confirm-modal-accept").click();
  await settle(window);

  assert.equal(leaveAnswer, true, "the click answers the dialog it was aimed at");
  assert.deepEqual(wipes, [], "no wipe is submitted by a click aimed at the leave dialog");
  assert.equal(document.getElementById("confirm-modal").classList.contains("hidden"), true);
  dom.window.close();
});

test("a confirm requested while one is open resolves false and leaves the open one untouched", async () => {
  const dom = await loadDOMWithScript(APP_BUNDLE, { html: PAGE });
  const { window } = dom;
  const { document } = window;

  let first;
  window.__ovumcyOpenConfirm("First?", "Yes first").then((accepted) => {
    first = accepted;
  });
  let second;
  window.__ovumcyOpenConfirm("Second?", "Yes second").then((accepted) => {
    second = accepted;
  });
  await settle(window);

  assert.equal(second, false, "the late request is refused at once");
  assert.equal(document.getElementById("confirm-modal-message").textContent, "First?");
  document.getElementById("confirm-modal-accept").click();
  await settle(window);
  assert.equal(first, true);

  const third = window.__ovumcyOpenConfirm("Third?", "Yes third");
  assert.equal(document.getElementById("confirm-modal-message").textContent, "Third?", "a closed dialog opens again");
  document.getElementById("confirm-modal-cancel").click();
  assert.equal(await third, false);
  dom.window.close();
});

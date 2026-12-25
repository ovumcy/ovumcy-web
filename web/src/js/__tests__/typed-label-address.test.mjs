// A label allowed for one webhook address is not carried as allowed to another:
// the redrawn notifications card keeps the typed text and unticks the box.

import test from "node:test";
import assert from "node:assert/strict";

import { htmx4Detail, loadDOMWithScript, readAppBundle } from "./_helpers.mjs";

const APP_BUNDLE = readAppBundle();

// A form as the server draws it: a stored rule's tick is its default.
const reminder = ({ address, stored = false }) => `<details id="settings-egress" open><summary>Card</summary>
  <form id="other" hx-delete="/reminders/1"></form>
  <form id="rule" hx-post="/reminders" data-settings-typed-form>
    <input type="hidden" name="day_form_account" value="a">
    <input type="hidden" name="shown_webhook_address" value="${address}">
    <input type="checkbox" name="send_label" value="true"${stored ? " checked" : ""}>
    <input type="text" name="label" value="">
    <p data-egress-send-label-reset hidden>unticked</p>
  </form></details>`;

async function redraw(t, { before, after, edit }) {
  const dom = await loadDOMWithScript(APP_BUNDLE, {
    html: `<!doctype html><html lang="en"><body>${reminder(before)}</body></html>`,
    url: "https://ovumcy.test/settings",
  });
  t.after(() => dom.window.close());
  const { document, FormData, CustomEvent } = dom.window;
  const field = (name) => document.getElementById("rule").elements.namedItem(name);
  edit(field);
  const elt = document.getElementById("other");
  const target = document.getElementById("settings-egress");
  const detail = htmx4Detail({
    elt,
    target,
    swap: "outerHTML",
    request: { body: new FormData(elt) },
    xhr: { status: 200, responseText: "" },
  });
  document.dispatchEvent(new CustomEvent("htmx:before:swap", { detail }));
  target.outerHTML = reminder(after);
  document.dispatchEvent(new CustomEvent("htmx:after:swap", { detail }));
  return { field, reset: document.querySelector("[data-egress-send-label-reset]") };
}

const typeAndTick = (field) => {
  field("label").value = "draft";
  field("send_label").checked = true;
};

test("the tick is taken off when the address changed, and the text stays", async (t) => {
  const { field, reset } = await redraw(t, { before: { address: "old" }, after: { address: "new" }, edit: typeAndTick });
  assert.equal(field("label").value, "draft");
  assert.equal(field("send_label").checked, false);
  assert.equal(field("shown_webhook_address").value, "new");
  assert.equal(reset.hidden, false);
});

test("the tick is kept when the address is the same", async (t) => {
  const { field, reset } = await redraw(t, { before: { address: "old" }, after: { address: "old" }, edit: typeAndTick });
  assert.equal(field("send_label").checked, true);
  assert.equal(reset.hidden, true);
});

test("a stored tick left alone follows the server's answer", async (t) => {
  const { field, reset } = await redraw(t, {
    before: { address: "old", stored: true },
    after: { address: "new", stored: true },
    edit: (f) => (f("label").value = "draft"),
  });
  assert.equal(field("send_label").checked, true);
  assert.equal(reset.hidden, true);
});

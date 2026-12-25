// A symptom form carries the values it was drawn with. Text carried over a swap
// into a form that was not sent keeps the value it was typed against, so the
// server can still tell that the stored one changed since.

import test from "node:test";
import assert from "node:assert/strict";

import { htmx4Detail, loadDOMWithScript, readAppBundle } from "./_helpers.mjs";

const APP_BUNDLE = readAppBundle();

const form = (id, name) => `<form id="${id}" hx-patch="/symptoms/${id}" data-settings-typed-form>
    <input type="hidden" name="base_name" value="${name}">
    <input type="text" name="name" value="${name}">
  </form>`;

const card = ({ first = "Alpha", second = "Other", error = "" } = {}) =>
  `<details id="settings-symptoms" open><summary>Card</summary>${form("one", first)}${form("two", second)}${
    error ? `<div class="status-error">${error}</div>` : ""
  }</details>`;

async function saveSecond(t, typed, answer) {
  const dom = await loadDOMWithScript(APP_BUNDLE, {
    html: `<!doctype html><html lang="en"><body>${card()}</body></html>`,
    url: "https://ovumcy.test/settings",
  });
  t.after(() => dom.window.close());
  const { document, FormData, CustomEvent } = dom.window;
  const field = (id, name) => document.getElementById(id).elements.namedItem(name);
  for (const [id, value] of Object.entries(typed)) {
    field(id, "name").value = value;
  }
  const elt = document.getElementById("two");
  const target = document.getElementById("settings-symptoms");
  const detail = htmx4Detail({
    elt,
    target,
    swap: "outerHTML",
    request: { body: new FormData(elt) },
    xhr: { status: 200, responseText: "" },
  });
  document.dispatchEvent(new CustomEvent("htmx:before:swap", { detail }));
  target.outerHTML = card(answer);
  document.dispatchEvent(new CustomEvent("htmx:after:swap", { detail }));
  return field;
}

test("text carried into an unsent form keeps the base it was typed against", async (t) => {
  const field = await saveSecond(t, { one: "Gamma" }, { first: "Beta" });
  assert.equal(field("one", "name").value, "Gamma");
  assert.equal(field("one", "base_name").value, "Alpha");
});

test("an untouched field takes the newer value and its base", async (t) => {
  const field = await saveSecond(t, { two: "Mine" }, { first: "Beta", second: "Mine" });
  assert.equal(field("one", "name").value, "Beta");
  assert.equal(field("one", "base_name").value, "Beta");
});

test("the refused form takes the base the answer drew", async (t) => {
  const field = await saveSecond(t, { two: "Mine" }, { second: "Theirs", error: "No" });
  assert.equal(field("two", "name").value, "Mine");
  assert.equal(field("two", "base_name").value, "Theirs");
});

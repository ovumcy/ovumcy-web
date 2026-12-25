// Beside an open save the closing page still says what it showed: a part of
// shown_day is blank (not checked) only when that save writes what it covers.

import test from "node:test";
import assert from "node:assert/strict";
import { readAppBundle, loadDOMWithScript } from "./_helpers.mjs";

const APP_BUNDLE = readAppBundle();

async function load({ entryExists = true, fromStoredStart = false } = {}) {
  const calls = [];
  const pending = [];
  const dom = await loadDOMWithScript(APP_BUNDLE, {
    html: `<!doctype html><html><head><meta name="csrf-token" content="t"></head><body>
      <div data-dashboard-editor>
        <form hx-put="/api/v1/days/2026-08-12" hx-swap="innerHTML" data-save-feedback
          data-dashboard-save-form data-dashboard-date="2026-08-12"
          data-today-entry-exists="${entryExists}" data-today-period-from-stored-start="${fromStoredStart}"
          data-autosave-clear-url="/api/v1/days/2026-08-12?source=dashboard">
          <input type="hidden" name="csrf_token" value="t">
          <input type="hidden" name="day_form_account" value="acc">
          <input type="hidden" name="shown_day" value="c.p.d">
          <input type="checkbox" name="is_period" value="true" data-period-toggle${fromStoredStart ? " checked" : ""}>
          <input type="checkbox" name="cycle_start" value="true">
          <select name="flow"><option value="none" selected>-</option><option value="light">l</option></select>
          <input name="bbt" value="36.60">
          <input type="checkbox" name="bbt_excluded" value="true">
          <textarea name="notes" data-dashboard-notes></textarea>
          <div class="save-status"></div>
          <div data-dashboard-autosave-indicator data-autosave-state="idle"></div>
        </form>
      </div></body></html>`,
    beforeRun: (window) => {
      window.fetch = (url, init) => {
        calls.push({ url: String(url), init: init || {} });
        return new Promise((resolve) => {
          pending.push(() =>
            resolve({ ok: true, status: 200, headers: { get: () => null }, text: () => Promise.resolve("") })
          );
        });
      };
    },
  });
  return { window: dom.window, calls, pending };
}

const settle = () => new Promise((resolve) => setTimeout(resolve, 0));

const EDITS = {
  notes: (field) => (field.value = "typed"),
  flow: (field) => (field.value = "light"),
  cycle_start: (field) => (field.checked = true),
  bbt_excluded: (field) => (field.checked = true),
  is_period: (field) => (field.checked = !field.checked),
  bbt: (field) => (field.value = field.value ? "" : "36.70"),
  // A reading typed anew, so that clearing it is the later edit.
  newReading: (field) => (field.value = "36.70"),
};

for (const [name, options, open, close, expected] of [
  ["a note, then an un-tick", {}, "notes", "is_period", "c.p.d"],
  ["a tick, then an un-tick", {}, "is_period", "is_period", "c..d"],
  ["a flow, then an un-tick", {}, "flow", "is_period", "c..d"],
  ["a cycle start, then an un-tick", {}, "cycle_start", "is_period", "c..d"],
  ["a note, then a cleared temperature", {}, "notes", "bbt", "c.p.d"],
  ["a temperature, then a cleared temperature", {}, "newReading", "bbt", "c.p."],
  ["an exclusion, then a cleared temperature", {}, "bbt_excluded", "bbt", "c.p."],
  ["a note that creates the stored start's row", { entryExists: false, fromStoredStart: true }, "notes", "is_period", "c..d"],
]) {
  test(`shown_day on unload beside an open save: ${name}`, async () => {
    const { window, calls, pending } = await load(options);
    const change = (edit) => {
      const field = window.document.querySelector(`[name=${edit === "newReading" ? "bbt" : edit}]`);
      EDITS[edit](field);
      field.dispatchEvent(new window.Event("change", { bubbles: true }));
    };
    const leave = async () => {
      window.dispatchEvent(new window.Event("pagehide"));
      await settle();
    };
    try {
      change(open);
      await leave();
      change(close);
      await leave();
      assert.equal(calls.length, 2);
      assert.equal(new URLSearchParams(String(calls[1].init.body)).get("shown_day"), expected);
    } finally {
      pending.splice(0).forEach((resolve) => resolve());
      await settle();
      window.close();
    }
  });
}

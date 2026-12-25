// Text typed while the undo that deletes the day is on its way is saved on the
// now empty day before the page reloads.

import test from "node:test";
import assert from "node:assert/strict";
import { readAppBundle, loadDOMWithScript } from "./_helpers.mjs";

const APP_BUNDLE = readAppBundle();
const settle = () => new Promise((resolve) => setTimeout(resolve, 0));

test("text typed during the undo's delete is saved, not dropped", async (t) => {
  const calls = [];
  const pending = [];
  const dom = await loadDOMWithScript(APP_BUNDLE, {
    html: `<!doctype html><html><head><meta name="csrf-token" content="t"></head><body>
      <div data-dashboard-editor>
        <form hx-put="/api/v1/days/2026-08-12" hx-swap="innerHTML" data-save-feedback
          data-dashboard-save-form data-dashboard-date="2026-08-12" data-today-entry-exists="false"
          data-autosave-clear-url="/api/v1/days/2026-08-12?source=dashboard" data-autosave-undo="Undo">
          <input type="hidden" name="csrf_token" value="t">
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
  const { window } = dom;
  t.after(() => window.close());
  const answer = async () => {
    pending.splice(0).forEach((resolve) => resolve());
    await settle();
    await settle();
  };
  const form = window.document.querySelector("form");
  const notes = form.querySelector("[name=notes]");
  const type = (value) => {
    notes.value = value;
    notes.dispatchEvent(new window.Event("change", { bubbles: true }));
  };

  type("first");
  window.dispatchEvent(new window.Event("pagehide"));
  await answer();
  window.document.querySelector("[data-dashboard-autosave-undo]").click();
  await settle();
  assert.equal(calls[1].init.method, "DELETE");
  type("typed during undo");
  await answer();

  assert.equal(calls.length, 3, "the newer text goes out before any reload");
  assert.equal(new URLSearchParams(String(calls[2].init.body)).get("notes"), "typed during undo");
  await answer();
  assert.equal(notes.value, "typed during undo");
});

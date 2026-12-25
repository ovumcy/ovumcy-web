// Undo goes back over its own step only: text typed since that step and never
// saved stays on the page, and a refused or lost delete leaves no blanked form
// for "Try again" to write.

import test from "node:test";
import assert from "node:assert/strict";
import { readAppBundle, loadDOMWithScript } from "./_helpers.mjs";

const APP_BUNDLE = readAppBundle();
const settle = () => new Promise((resolve) => setTimeout(resolve, 0));

async function dashboard(t, entryExists) {
  const calls = [];
  const pending = [];
  const dom = await loadDOMWithScript(APP_BUNDLE, {
    html: `<!doctype html><html><head><meta name="csrf-token" content="t"></head><body>
      <div data-dashboard-editor>
        <form hx-put="/api/v1/days/2026-08-12" hx-swap="innerHTML" data-save-feedback
          data-dashboard-save-form data-dashboard-date="2026-08-12" data-today-entry-exists="${entryExists}"
          data-autosave-clear-url="/api/v1/days/2026-08-12?source=dashboard" data-autosave-undo="Undo">
          <input type="hidden" name="csrf_token" value="t">
          <input type="radio" name="mood" value="2"><input type="radio" name="mood" value="4">
          <textarea name="notes" data-dashboard-notes></textarea>
          <div class="save-status"></div>
          <div data-dashboard-autosave-indicator data-autosave-state="idle"></div>
        </form>
      </div></body></html>`,
    beforeRun: (window) => {
      window.fetch = (url, init) => {
        calls.push({ url: String(url), init: init || {} });
        return new Promise((resolve, reject) => {
          pending.push((outcome) => {
            if (outcome === "lost") {
              reject(new Error("offline"));
              return;
            }
            const status = outcome || 200;
            resolve({ ok: status < 400, status, headers: { get: () => null }, text: () => Promise.resolve("") });
          });
        });
      };
    },
  });
  const { window } = dom;
  t.after(() => window.close());
  const form = window.document.querySelector("form");
  const notes = form.querySelector("[name=notes]");
  const mood = form.querySelector("[name=mood][value='4']");
  const changed = (node) => node.dispatchEvent(new window.Event("change", { bubbles: true }));
  const answer = async (outcome) => {
    pending.splice(0).forEach((resolve) => resolve(outcome));
    await settle();
    await settle();
  };
  // The mood is tapped and saved, then a note is typed and not saved yet.
  mood.checked = true;
  changed(mood);
  window.dispatchEvent(new window.Event("pagehide"));
  await answer();
  notes.value = "never saved";
  changed(notes);
  const undo = async () => {
    window.document.querySelector("[data-dashboard-autosave-undo]").click();
    await settle();
  };
  return { window, form, notes, mood, calls, answer, undo };
}

const sent = (call) => new URLSearchParams(String(call.init.body));

test("undo keeps a note its step did not change", async (t) => {
  const page = await dashboard(t, true);
  await page.undo();
  assert.equal(page.mood.checked, false, "the step is undone");
  assert.equal(page.notes.value, "never saved");
  assert.equal(sent(page.calls[1]).get("notes"), "never saved");
});

test("the deleting undo keeps the unsaved note and writes it on the empty day", async (t) => {
  const page = await dashboard(t, false);
  await page.undo();
  assert.equal(page.calls[1].init.method, "DELETE");
  assert.equal(page.notes.value, "never saved");
  await page.answer();
  assert.equal(page.calls.length, 3);
  assert.equal(sent(page.calls[2]).get("notes"), "never saved");
});

for (const outcome of [409, "lost"]) {
  test(`a deleting undo answered ${outcome} puts the step back for the retry`, async (t) => {
    const page = await dashboard(t, false);
    await page.undo();
    await page.answer(outcome);
    assert.equal(page.mood.checked, true);
    assert.equal(page.notes.value, "never saved");
    page.window.__ovumcyRetryDashboardAutosave(page.form);
    await settle();
    assert.equal(sent(page.calls[2]).get("notes"), "never saved");
    assert.notEqual(sent(page.calls[2]).get("mood"), "", "the retry does not write a blanked mood");
  });
}

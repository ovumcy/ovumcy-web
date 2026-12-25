// "Clear today" sits outside the day form: once it is sent, what the form was
// still waiting to save must not be written back into the cleared day.

import test from "node:test";
import assert from "node:assert/strict";
import { htmx4Detail, loadDOMWithScript, readAppBundle } from "./_helpers.mjs";

const APP_BUNDLE = readAppBundle();
const DAY = "2026-08-12";

async function dashboard(t) {
  const calls = [];
  const pending = [];
  const dom = await loadDOMWithScript(APP_BUNDLE, {
    html: `<!doctype html><html><body>
      <div data-dashboard-editor>
        <form hx-put="/api/v1/days/${DAY}" data-save-feedback data-dashboard-save-form
          data-dashboard-date="${DAY}" data-today-entry-exists="true">
          <input type="radio" name="mood" value="4"><input type="radio" name="mood" value="2">
          <textarea name="notes" data-dashboard-notes></textarea>
          <div class="save-status"></div>
          <div data-dashboard-autosave-indicator data-autosave-state="idle"></div>
        </form>
        <button type="button" data-dashboard-clear-button data-dashboard-date="${DAY}">Clear</button>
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
  const form = window.document.querySelector("form");
  const button = window.document.querySelector("button");
  const notes = form.querySelector("[name=notes]");
  const mood = form.querySelector("[name=mood]");
  const changed = (node) => node.dispatchEvent(new window.Event("change", { bubbles: true }));
  // One request: htmx hands the same ctx to every event of it.
  const detail = htmx4Detail({ elt: button });
  const fire = (name) => button.dispatchEvent(new window.CustomEvent(name, { bubbles: true, detail }));
  const refuse = () => {
    const answered = htmx4Detail({ elt: button, successful: false }).ctx;
    Object.assign(detail.ctx, { status: answered.status });
    fire("htmx:finally:request");
  };
  notes.value = "pending";
  changed(notes);
  fire("htmx:before:request");
  const leave = () => window.dispatchEvent(new window.Event("pagehide"));
  const sent = () => calls.map((call) => Object.fromEntries(new URLSearchParams(String(call.init.body))));
  const other = form.querySelector("[name=mood][value='2']");
  const answer = async () => {
    pending.splice(0).forEach((resolve) => resolve());
    await new Promise((resolve) => setTimeout(resolve, 0));
    await new Promise((resolve) => setTimeout(resolve, 0));
  };
  return { form, mood, other, changed, refuse, leave, sent, answer };
}

test("a sent clear cancels the pending autosave", async (t) => {
  const page = await dashboard(t);
  assert.equal(page.form.dataset.autosaveDirty, undefined);
  assert.equal(page.form.__ovumcyAutosaveTimer, 0);
  page.leave();
  assert.deepEqual(page.sent(), []);
});

test("an edit made after the click is saved alone", async (t) => {
  const page = await dashboard(t);
  page.mood.checked = true;
  page.changed(page.mood);
  page.leave();
  assert.equal(page.sent()[0].mood, "4");
  assert.equal(page.sent()[0].notes, undefined, "the cleared text is not written back");
});

test("a refused clear puts the pending save back", async (t) => {
  const page = await dashboard(t);
  page.refuse();
  assert.equal(page.form.dataset.autosaveDirty, "true");
  assert.ok(page.form.__ovumcyAutosaveTimer);
  page.leave();
  assert.equal(page.sent()[0].notes, "pending");
});

test("a refused clear keeps the base an Enter save moved meanwhile", async (t) => {
  const page = await dashboard(t);
  page.mood.checked = true;
  page.changed(page.mood);
  const window = page.form.ownerDocument.defaultView;
  const detail = htmx4Detail({ elt: page.form, request: { method: "PUT", body: new window.FormData(page.form) } });
  const fire = (name) => page.form.dispatchEvent(new window.CustomEvent(name, { bubbles: true, detail }));
  fire("htmx:config:request");
  fire("htmx:before:request");
  Object.assign(detail.ctx, { status: "response received", response: { status: 200, headers: { get: () => null } } });
  fire("htmx:finally:request");
  page.refuse();
  page.other.checked = true;
  page.changed(page.other);
  page.leave();
  const next = page.sent()[0];
  assert.equal(next.base_mood, "4");
  assert.equal(next.base_notes, "");
});

test("a refused clear keeps the base an autosave moved meanwhile", async (t) => {
  const page = await dashboard(t);
  page.mood.checked = true;
  page.changed(page.mood);
  page.leave();
  await page.answer();
  page.refuse();
  page.other.checked = true;
  page.changed(page.other);
  page.leave();
  const next = page.sent()[1];
  assert.equal(next.mood, "2");
  assert.equal(next.base_mood, "4", "the accepted mood is what the server holds");
  assert.equal(next.notes, "pending");
  assert.equal(next.base_notes, "", "the text never sent still has its old base");
});

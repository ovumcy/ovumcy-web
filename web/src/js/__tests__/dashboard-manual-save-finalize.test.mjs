// The dashboard journal is autosave-only, so the only thing a manual htmx save
// finalizer has to do is stand down: stop the pending timers, drop the dirty
// flag, and leave the indicator idle. That outcome does not depend on whether
// the request succeeded — the failure notice is rendered by the save-status
// swap, not by the indicator row — which is why the finalizer's two arms were
// byte-identical and one of them was dead.
//
// Collapsing them changes no behaviour, and this pin is what says so: the same
// end state must hold for a successful request and for a failed one. It is an
// equivalence pin, not a defect detector — the rule that detects identical
// branches (sonarjs/no-identical-branches) is not enabled here and adding a
// lint dependency for one call site is not worth it.

import test from "node:test";
import assert from "node:assert/strict";
import { readAppBundle, loadDOMWithScript, htmx4Detail } from "./_helpers.mjs";

const APP_BUNDLE = readAppBundle();
const TODAY = "2026-08-25";

function dashboardPage() {
  return `<!doctype html><html><head><meta name="csrf-token" content="unit-test-token"></head><body>
  <div data-dashboard-editor>
    <form
      hx-put="/api/v1/days/${TODAY}"
      hx-target="#save-status"
      hx-swap="innerHTML"
      data-save-feedback
      data-dashboard-save-form
      data-dashboard-date="${TODAY}"
      data-today-entry-exists="true"
      data-autosave-saving="Saving..."
      data-autosave-saved="Saved">
      <input type="hidden" name="csrf_token" value="unit-test-token">
      <input type="radio" name="mood" value="4">
      <div id="save-status" class="save-status" aria-live="polite"></div>
      <div class="dashboard-autosave-indicator" data-dashboard-autosave-indicator data-autosave-state="saving" aria-live="polite"></div>
    </form>
  </div>
</body></html>`;
}

async function finalizeManualSave(successful) {
  const dom = await loadDOMWithScript(APP_BUNDLE, { html: dashboardPage() });
  const { document } = dom.window;
  const form = document.querySelector("[data-dashboard-save-form]");
  form.dataset.autosaveDirty = "true";

  form.dispatchEvent(
    new dom.window.CustomEvent("htmx:finally:request", {
      bubbles: true,
      detail: htmx4Detail({ elt: form, successful }),
    }),
  );

  return {
    dirty: form.dataset.autosaveDirty,
    indicator: document
      .querySelector("[data-dashboard-autosave-indicator]")
      .getAttribute("data-autosave-state"),
  };
}

test("a successful manual save leaves the journal clean and the indicator idle", async () => {
  const state = await finalizeManualSave(true);
  assert.equal(state.dirty, undefined);
  assert.equal(state.indicator, "idle");
});

test("a failed manual save leaves the journal clean and the indicator idle", async () => {
  const state = await finalizeManualSave(false);
  assert.equal(state.dirty, undefined);
  assert.equal(
    state.indicator,
    "idle",
    "the indicator row reports save state, not save outcome: the failure notice is the save-status swap's job",
  );
});

// Enter in a journal field sends the form through htmx. Whatever changes after
// the request left is not in it, so its answer leaves that edit marked.
for (const successful of [true, false]) {
  test(`an edit made while a manual save is open stays to be saved (successful: ${successful})`, async () => {
    const dom = await loadDOMWithScript(APP_BUNDLE, { html: dashboardPage() });
    const { window } = dom;
    const form = window.document.querySelector("[data-dashboard-save-form]");
    const mood = form.querySelector("[name=mood]");
    const fire = (name, detail) => form.dispatchEvent(new window.CustomEvent(name, { bubbles: true, detail }));

    fire("htmx:config:request", htmx4Detail({ elt: form, request: { method: "PUT", body: new window.FormData(form) } }));
    mood.checked = true;
    mood.dispatchEvent(new window.Event("change", { bubbles: true }));
    fire("htmx:finally:request", htmx4Detail({ elt: form, successful }));

    assert.equal(form.dataset.autosaveDirty, "true");
    assert.ok(form.__ovumcyAutosaveTimer, "the pending autosave stays armed");
    window.close();
  });
}

// htmx holds a second Enter until the first save is answered, or drops it.
test("a second Enter leaves the first request's own body as the base", async () => {
  const dom = await loadDOMWithScript(APP_BUNDLE, {
    html: `<!doctype html><html><body>
      <form hx-put="/api/v1/days/${TODAY}" data-save-feedback data-day-editor-form data-day-editor-date="${TODAY}">
        <input type="hidden" name="shown_day" value="before">
        <textarea name="notes">stored</textarea>
      </form></body></html>`,
  });
  const { window } = dom;
  const form = window.document.querySelector("form");
  const notes = form.querySelector("[name=notes]");
  const press = (text) => {
    notes.value = text;
    const detail = htmx4Detail({ elt: form, request: { method: "PUT", body: new window.FormData(form) } });
    const fire = (name) => form.dispatchEvent(new window.CustomEvent(name, { bubbles: true, detail }));
    fire("htmx:config:request");
    return {
      issue: () => fire("htmx:before:request"),
      sent: () => new URLSearchParams(detail.ctx.request.body),
      answer: () => {
        Object.assign(detail.ctx, htmx4Detail({ elt: form, successful: true }).ctx, { request: detail.ctx.request, ovumcyDayPatch: detail.ctx.ovumcyDayPatch });
        fire("htmx:finally:request");
      },
    };
  };

  const first = press("one");
  first.issue();
  const second = press("two");
  form.querySelector("[name=shown_day]").value = "after";
  first.answer();
  const baseNote = () => new Map(form.__ovumcyDayBaseEntries).get("notes");
  assert.equal(baseNote(), "one");

  second.issue();
  assert.equal(second.sent().get("base_notes"), "one", "the held request is diffed against what the first left");
  assert.equal(second.sent().get("shown_day"), "after");
  second.answer();
  assert.equal(baseNote(), "two");
  window.close();
});

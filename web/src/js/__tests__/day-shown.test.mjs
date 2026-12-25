// shown_day follows the server: an accepted save hands the page its new value,
// for the day form and the delete control alike, and a refused un-tick puts the
// box back so the next one asks again.

import test from "node:test";
import assert from "node:assert/strict";
import { readAppBundle, loadDOMWithScript } from "./_helpers.mjs";

const APP_BUNDLE = readAppBundle();

async function load() {
  const dom = await loadDOMWithScript(APP_BUNDLE, {
    html: `<!doctype html><html><head></head><body>
      <form data-dashboard-save-form data-dashboard-date="2026-08-12">
        <input type="hidden" name="shown_day" value="a.b.c">
        <input type="checkbox" name="is_period" value="true" data-period-toggle>
      </form>
      <button type="button" data-dashboard-clear-button data-dashboard-date="2026-08-12"
        hx-vals='{"day_form_account":"acc","shown_day":"a.b.c"}'></button>
    </body></html>`,
  });
  const { document } = dom.window;
  return {
    window: dom.window,
    form: document.querySelector("form"),
    input: document.querySelector('input[name="shown_day"]'),
    toggle: document.querySelector("[data-period-toggle]"),
    clear: document.querySelector("[data-dashboard-clear-button]"),
  };
}

test("an answered shown_day reaches the form and the delete button", async () => {
  const { window, form, input, clear } = await load();
  window.__ovumcyApplyDayShownHeader(form, "d.e.f");
  assert.equal(input.value, "d.e.f");
  assert.deepEqual(JSON.parse(clear.getAttribute("hx-vals")), { day_form_account: "acc", shown_day: "d.e.f" });
  // An answer without the header leaves what the page carries.
  window.__ovumcyApplyDayShownHeader(form, null);
  assert.equal(input.value, "d.e.f");
});

test("a refused un-tick is ticked again and carries the current question", async () => {
  const { window, form, input, toggle } = await load();
  window.__ovumcyRevertRefusedPeriodOff(form, "a.z.c", encodeURIComponent("Ask again?"), "");
  assert.equal(toggle.checked, true);
  assert.equal(toggle.getAttribute("data-period-off-confirm"), "Ask again?");
  assert.equal(input.value, "a.z.c");
});

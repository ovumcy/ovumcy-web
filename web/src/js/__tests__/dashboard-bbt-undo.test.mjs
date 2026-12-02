// The exclusion and the measurement details wait for a reading: clearing the
// reading disables and clears them. Undo restores the reading and their values,
// and must open them again, or the undo's own save (read from the form) leaves
// them out and the restored reading is stored without them.

import test from "node:test";
import assert from "node:assert/strict";
import { readAppBundle, loadDOMWithScript } from "./_helpers.mjs";

const APP_BUNDLE = readAppBundle();
const TODAY = "2026-03-10";

function dashboardPage() {
  return `<!doctype html><html><head><meta name="csrf-token" content="unit-test-token"></head><body>
  <div data-dashboard-editor>
    <form
      hx-put="/api/v1/days/${TODAY}"
      data-save-feedback
      data-dashboard-save-form
      data-dashboard-date="${TODAY}"
      data-today-entry-exists="true"
      data-autosave-saving="Saving..."
      data-autosave-saved="Saved"
      data-autosave-undo="Undo">
      <input type="hidden" name="csrf_token" value="unit-test-token">
      <fieldset>
        <input type="text" id="dashboard-bbt" name="bbt" value="36.6" data-temperature-input
          data-temperature-separator="." data-temperature-min="34" data-temperature-max="43"
          data-temperature-range-error="range">
        <input type="checkbox" id="dashboard-bbt-excluded" name="bbt_excluded" value="true" data-bbt-excluded-toggle checked>
        <div data-bbt-details>
          <input type="time" id="dashboard-bbt-time" name="bbt_time" value="07:15">
          <select id="dashboard-bbt-site" name="bbt_site">
            <option value="">-</option><option value="oral" selected>oral</option>
          </select>
          <input type="checkbox" id="dashboard-bbt-new-thermometer" name="new_thermometer" value="true" checked>
        </div>
      </fieldset>
      <div class="save-status" aria-live="polite"></div>
      <div data-dashboard-autosave-indicator data-autosave-state="idle"></div>
    </form>
  </div>
</body></html>`;
}

function okResponse(text) {
  return { ok: true, status: 200, headers: { get: () => null }, text: () => Promise.resolve(text) };
}

async function settle() {
  for (let round = 0; round < 3; round++) {
    await new Promise((resolve) => setTimeout(resolve, 0));
  }
}

test("undoing a cleared reading opens its exclusion and details again and saves them", async () => {
  const calls = [];
  const dom = await loadDOMWithScript(APP_BUNDLE, {
    html: dashboardPage(),
    url: "https://ovumcy.test/dashboard",
    beforeRun: (window) => {
      window.fetch = (url, init) => {
        calls.push({ url: String(url), init: init || {} });
        return Promise.resolve(okResponse(""));
      };
    },
  });
  try {
    const window = dom.window;
    const document = window.document;
    const reading = document.getElementById("dashboard-bbt");
    const dependents = ["dashboard-bbt-excluded", "dashboard-bbt-time", "dashboard-bbt-site", "dashboard-bbt-new-thermometer"]
      .map((id) => document.getElementById(id));

    reading.value = "";
    reading.dispatchEvent(new window.Event("input", { bubbles: true }));
    reading.dispatchEvent(new window.Event("change", { bubbles: true }));
    for (const field of dependents) {
      assert.equal(field.disabled, true, `${field.id} waits for a reading`);
    }
    window.dispatchEvent(new window.Event("pagehide"));
    await settle();

    document
      .querySelector("[data-dashboard-autosave-undo]")
      .dispatchEvent(new window.MouseEvent("click", { bubbles: true, cancelable: true }));
    assert.equal(reading.value, "36.6");
    for (const field of dependents) {
      assert.equal(field.disabled, false, `${field.id} opens beside the restored reading`);
    }

    await settle();
    const patches = calls.filter((call) => call.init.method === "PATCH");
    assert.equal(patches.length, 2, "the clear and the undo were both saved");
    const undoBody = new URLSearchParams(String(patches[1].init.body));
    assert.equal(undoBody.get("bbt"), "36.6");
    assert.equal(undoBody.get("bbt_excluded"), "true");
    assert.equal(undoBody.get("bbt_time"), "07:15");
    assert.equal(undoBody.get("bbt_site"), "oral");
    assert.equal(undoBody.get("new_thermometer"), "true");
  } finally {
    dom.window.close();
  }
});

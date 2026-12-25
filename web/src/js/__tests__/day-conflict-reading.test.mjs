// Clearing a temperature is refused when its details changed elsewhere, although
// the reading itself is the one this page was shown. "Take theirs" then keeps
// the stored reading with everything that describes it; "keep mine" clears it.

import test from "node:test";
import assert from "node:assert/strict";
import { readAppBundle, loadDOMWithScript } from "./_helpers.mjs";

const APP_BUNDLE = readAppBundle();
const TODAY = "2026-03-10";
const CONFLICT = '<div class="status-error" data-flash-key="daylog.save_conflict" data-flash-status="error">changed</div>';

function dashboardPage(time, shown) {
  return `<!doctype html><html><head><meta name="csrf-token" content="unit-test-token"></head><body>
  <div data-dashboard-editor>
    <form
      hx-put="/api/v1/days/${TODAY}"
      data-save-feedback
      data-dashboard-save-form
      data-dashboard-date="${TODAY}"
      data-today-entry-exists="true"
      data-day-conflict-refresh-url="/dashboard">
      <input type="hidden" name="csrf_token" value="unit-test-token">
      <input type="hidden" name="shown_day" value="${shown}">
      <fieldset>
        <input type="text" id="dashboard-bbt" name="bbt" value="36.6" data-temperature-input
          data-temperature-separator="." data-temperature-min="34" data-temperature-max="43"
          data-temperature-range-error="range">
        <input type="checkbox" id="dashboard-bbt-excluded" name="bbt_excluded" value="true" data-bbt-excluded-toggle checked>
        <div data-bbt-details>
          <input type="time" id="dashboard-bbt-time" name="bbt_time" value="${time}">
          <select id="dashboard-bbt-site" name="bbt_site"><option value="">-</option><option value="oral" selected>oral</option></select>
          <input type="checkbox" id="dashboard-bbt-new-thermometer" name="new_thermometer" value="true">
        </div>
      </fieldset>
      <div class="save-status" aria-live="polite"></div>
      <div data-dashboard-autosave-indicator data-autosave-state="idle"></div>
    </form>
  </div>
</body></html>`;
}

function answer(status, text) {
  return { ok: status < 300, status, headers: { get: () => null }, text: () => Promise.resolve(text) };
}

async function settle() {
  for (let round = 0; round < 4; round++) {
    await new Promise((resolve) => setTimeout(resolve, 0));
  }
}

async function clearReadingAndChoose(choice) {
  const patches = [];
  const dom = await loadDOMWithScript(APP_BUNDLE, {
    html: dashboardPage("", "a.b.c"),
    url: "https://ovumcy.test/dashboard",
    beforeRun: (window) => {
      window.fetch = (_url, init = {}) => {
        if ((init.method || "GET") === "GET") {
          return Promise.resolve(answer(200, dashboardPage("06:30", "d.b.e")));
        }
        patches.push(new URLSearchParams(String(init.body)));
        return Promise.resolve(patches.length === 1 ? answer(409, CONFLICT) : answer(200, ""));
      };
    },
  });
  const { window } = dom;
  const reading = window.document.getElementById("dashboard-bbt");
  reading.value = "";
  reading.dispatchEvent(new window.Event("input", { bubbles: true }));
  reading.dispatchEvent(new window.Event("change", { bubbles: true }));
  window.dispatchEvent(new window.Event("pagehide"));
  await settle();
  window.document
    .querySelector(`[data-day-conflict-choice='${choice}']`)
    .dispatchEvent(new window.MouseEvent("click", { bubbles: true, cancelable: true }));
  await settle();
  return { dom, patches };
}

test("take theirs keeps the reading whose details changed elsewhere", async () => {
  const { dom, patches } = await clearReadingAndChoose("theirs");
  try {
    const field = (id) => dom.window.document.getElementById(id);
    assert.equal(patches.length, 1, "nothing is left to save");
    assert.equal(field("dashboard-bbt").value, "36.6");
    assert.equal(field("dashboard-bbt-time").value, "06:30");
    assert.equal(field("dashboard-bbt-site").value, "oral");
    assert.equal(field("dashboard-bbt-excluded").checked, true);
  } finally {
    dom.window.close();
  }
});

test("keep mine clears that reading against the day read again", async () => {
  const { dom, patches } = await clearReadingAndChoose("mine");
  try {
    assert.equal(patches.length, 2);
    assert.deepEqual(patches[1].getAll("bbt"), [""]);
    assert.equal(patches[1].get("shown_day"), "d.b.e");
  } finally {
    dom.window.close();
  }
});

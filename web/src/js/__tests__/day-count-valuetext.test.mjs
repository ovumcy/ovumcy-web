// The cycle and period sliders show an abbreviated readout ("28 d", «28 дн.»),
// which a screen reader reads letter by letter. Each slider's aria-valuetext
// carries the full pluralised value and follows the slider as it moves
// (WEB-566).

import test from "node:test";
import assert from "node:assert/strict";
import { readAppBundle, loadDOMWithScript } from "./_helpers.mjs";

const APP_BUNDLE = readAppBundle();

const RU_PATTERNS = 'data-day-count-one="%d день" data-day-count-few="%d дня" data-day-count-many="%d дней" data-day-count-other="%d дней"';

const ONBOARDING = `<!doctype html><html lang="ru"><head></head><body>
  <section data-onboarding-flow data-initial-step="2" data-lang="ru" data-cycle-length="28" data-period-length="5">
    <div data-onboarding-panel="1" hidden></div>
    <div data-onboarding-panel="2">
      <form data-onboarding-form-step="2" ${RU_PATTERNS}>
        <input type="range" min="15" max="90" value="28" aria-valuetext="28 дней" data-onboarding-cycle-length>
        <input type="range" min="1" max="14" value="5" aria-valuetext="5 дней" data-onboarding-period-length>
      </form>
    </div>
  </section></body></html>`;

const SETTINGS = `<!doctype html><html lang="ru"><head></head><body>
  <section data-settings-cycle-form>
    <form data-settings-draft-form="cycle">
      <div ${RU_PATTERNS}>
        <input type="range" min="15" max="90" value="28" aria-valuetext="28 дней" data-settings-cycle-length>
        <span data-settings-cycle-length-value>28</span>
        <input type="range" min="1" max="14" value="5" aria-valuetext="5 дней" data-settings-period-length>
        <span data-settings-period-length-value>5</span>
      </div>
    </form>
  </section></body></html>`;

function slide(window, input, value) {
  input.value = String(value);
  input.dispatchEvent(new window.Event("input", { bubbles: true }));
}

for (const [name, html, cycle, period] of [
  ["onboarding", ONBOARDING, "[data-onboarding-cycle-length]", "[data-onboarding-period-length]"],
  ["settings", SETTINGS, "[data-settings-cycle-length]", "[data-settings-period-length]"],
]) {
  test(`${name}: aria-valuetext follows the slider in the language's plural form`, async () => {
    const dom = await loadDOMWithScript(APP_BUNDLE, { html });
    try {
      const { window } = dom;
      const cycleInput = window.document.querySelector(cycle);
      const periodInput = window.document.querySelector(period);

      for (const [value, spoken] of [[21, "21 день"], [22, "22 дня"], [25, "25 дней"], [31, "31 день"]]) {
        slide(window, cycleInput, value);
        assert.equal(cycleInput.getAttribute("aria-valuetext"), spoken);
      }
      for (const [value, spoken] of [[1, "1 день"], [3, "3 дня"], [7, "7 дней"], [12, "12 дней"]]) {
        slide(window, periodInput, value);
        assert.equal(periodInput.getAttribute("aria-valuetext"), spoken);
      }
    } finally {
      dom.window.close();
    }
  });
}

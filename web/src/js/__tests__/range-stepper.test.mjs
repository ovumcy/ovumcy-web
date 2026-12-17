// The −/+ buttons beside a range move it one step within its own min and
// max, and the move reaches every listener a drag reaches: the onboarding
// readout and aria-valuetext follow, and a button at its bound reads
// aria-disabled and moves nothing.

import test from "node:test";
import assert from "node:assert/strict";
import { readAppBundle, loadDOMWithScript } from "./_helpers.mjs";

const APP_BUNDLE = readAppBundle();

const ONBOARDING = `<!doctype html><html lang="en"><head></head><body>
  <section data-onboarding-flow data-initial-step="2" data-lang="en" data-cycle-length="28" data-period-length="2">
    <div data-onboarding-panel="1" hidden></div>
    <div data-onboarding-panel="2">
      <form data-onboarding-form-step="2" data-day-count-one="%d day" data-day-count-few="%d days" data-day-count-many="%d days" data-day-count-other="%d days">
        <button type="button" data-range-step="-1" data-range-step-target="cycle-length">-</button>
        <span data-onboarding-cycle-length-value>28</span>
        <button type="button" data-range-step="1" data-range-step-target="cycle-length">+</button>
        <input id="cycle-length" type="range" min="15" max="90" value="28" data-onboarding-cycle-length>
        <button type="button" data-range-step="-1" data-range-step-target="period-length">-</button>
        <span data-onboarding-period-length-value>2</span>
        <button type="button" data-range-step="1" data-range-step-target="period-length">+</button>
        <input id="period-length" type="range" min="1" max="14" value="2" data-onboarding-period-length>
      </form>
    </div>
  </section></body></html>`;

function buttons(document, target) {
  return {
    down: document.querySelector(`[data-range-step="-1"][data-range-step-target="${target}"]`),
    up: document.querySelector(`[data-range-step="1"][data-range-step-target="${target}"]`),
  };
}

test("a stepper button moves its range one step and the readout follows", async () => {
  const dom = await loadDOMWithScript(APP_BUNDLE, { html: ONBOARDING });
  try {
    const { document } = dom.window;
    const cycle = document.getElementById("cycle-length");
    const { down, up } = buttons(document, "cycle-length");

    up.click();
    assert.equal(cycle.value, "29");
    assert.equal(document.querySelector("[data-onboarding-cycle-length-value]").textContent, "29");
    assert.equal(cycle.getAttribute("aria-valuetext"), "29 days");

    down.click();
    down.click();
    assert.equal(cycle.value, "27");
    assert.equal(document.querySelector("[data-onboarding-cycle-length-value]").textContent, "27");
  } finally {
    dom.window.close();
  }
});

test("a stepper at its bound reads aria-disabled and moves nothing", async () => {
  const dom = await loadDOMWithScript(APP_BUNDLE, { html: ONBOARDING });
  try {
    const { document } = dom.window;
    const period = document.getElementById("period-length");
    const { down, up } = buttons(document, "period-length");

    assert.equal(down.getAttribute("aria-disabled"), null);
    down.click();
    assert.equal(period.value, "1");
    assert.equal(down.getAttribute("aria-disabled"), "true");

    down.click();
    assert.equal(period.value, "1");

    up.click();
    assert.equal(period.value, "2");
    assert.equal(down.getAttribute("aria-disabled"), null);
    assert.equal(up.getAttribute("aria-disabled"), null);
  } finally {
    dom.window.close();
  }
});

test("a step a listener clamps back leaves its button at a bound", async () => {
  const dom = await loadDOMWithScript(APP_BUNDLE, {
    html: `<!doctype html><html lang="en"><head></head><body>
      <button type="button" data-range-step="1" data-range-step-target="capped">+</button>
      <input id="capped" type="range" min="0" max="10" value="4">
    </body></html>`,
  });
  try {
    const { document } = dom.window;
    const range = document.getElementById("capped");
    const up = document.querySelector('[data-range-step="1"]');
    range.addEventListener("input", () => {
      if (Number(range.value) > 4) {
        range.value = "4";
      }
    });

    assert.equal(up.getAttribute("aria-disabled"), null);
    up.click();
    assert.equal(range.value, "4");
    assert.equal(up.getAttribute("aria-disabled"), "true");
  } finally {
    dom.window.close();
  }
});

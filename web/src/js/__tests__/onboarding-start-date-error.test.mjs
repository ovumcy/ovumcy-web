// Step 1's Next with no date picked: htmx sends from its own submit listener on
// the form, so the refusal has to stop the event before it gets there and show
// itself under the picker, not in the status line below the skip link
// (WEB-644 L3).

import test from "node:test";
import assert from "node:assert/strict";
import { readAppBundle, loadDOMWithScript } from "./_helpers.mjs";

const APP_BUNDLE = readAppBundle();
const REQUIRED = "Choose the first day of your last period.";

function onboardingPage(selectedDate) {
  return `<!doctype html><html lang="en"><head></head><body>
  <section data-onboarding-flow data-initial-step="1" data-lang="en"
    data-min-date="2026-09-10" data-max-date="2026-10-20" data-last-period-start="${selectedDate}">
    <div data-onboarding-panel="1">
      <form data-onboarding-form-step="1">
        <div data-onboarding-picker role="group" data-required-message="${REQUIRED}" data-out-of-range-message="Out of range">
          <input type="hidden" data-onboarding-start-date name="last_period_start" value="${selectedDate}">
          <div data-onboarding-day-options></div>
          <p data-onboarding-selected-row hidden><strong data-onboarding-selected-date></strong></p>
          <p id="onboarding-start-date-error" role="alert" hidden data-onboarding-start-date-error></p>
        </div>
        <button type="submit" data-onboarding-step1-submit>Next</button>
        <button type="submit" name="skip_last_period" value="1" data-onboarding-skip-start>Skip</button>
        <div id="onboarding-step1-status"></div>
      </form>
    </div>
    <div data-onboarding-panel="2" hidden></div>
  </section></body></html>`;
}

// Submits the form the way a click does and reports whether a listener on the
// form itself, where htmx listens, saw the event.
function submit(window, submitterSelector) {
  const document = window.document;
  const form = document.querySelector("form");
  let reachedForm = false;
  const onForm = () => {
    reachedForm = true;
  };
  form.addEventListener("submit", onForm);
  const event = new window.Event("submit", { bubbles: true, cancelable: true });
  Object.defineProperty(event, "submitter", { value: document.querySelector(submitterSelector) });
  form.dispatchEvent(event);
  form.removeEventListener("submit", onForm);
  return { reachedForm, cancelled: event.defaultPrevented };
}

test("Next with no date never reaches the form's own listener and shows the error under the picker", async () => {
  const dom = await loadDOMWithScript(APP_BUNDLE, { html: onboardingPage("") });
  try {
    const document = dom.window.document;
    const outcome = submit(dom.window, "[data-onboarding-step1-submit]");

    assert.equal(outcome.reachedForm, false, "htmx never sees the submit");
    assert.equal(outcome.cancelled, true);
    const error = document.querySelector("[data-onboarding-start-date-error]");
    assert.equal(error.hidden, false);
    assert.equal(error.textContent, REQUIRED);
    assert.equal(document.querySelector("[data-onboarding-picker]").getAttribute("aria-describedby"), "onboarding-start-date-error");
    assert.equal(document.querySelector("#onboarding-step1-status").textContent, "", "no second copy below the skip link");
  } finally {
    dom.window.close();
  }
});

test("Skip with no date, and Next with a date, go through to the form", async () => {
  for (const [selected, submitter] of [["", "[data-onboarding-skip-start]"], ["2026-10-05", "[data-onboarding-step1-submit]"]]) {
    const dom = await loadDOMWithScript(APP_BUNDLE, { html: onboardingPage(selected) });
    try {
      const document = dom.window.document;
      const outcome = submit(dom.window, submitter);
      assert.equal(outcome.reachedForm, true, `selected=${selected || "none"}`);
      assert.equal(document.querySelector("[data-onboarding-start-date-error]").hidden, true);
      assert.equal(document.querySelector("[data-onboarding-picker]").hasAttribute("aria-describedby"), false);
    } finally {
      dom.window.close();
    }
  }
});

test("picking a day withdraws the error", async () => {
  const dom = await loadDOMWithScript(APP_BUNDLE, { html: onboardingPage("") });
  try {
    const document = dom.window.document;
    submit(dom.window, "[data-onboarding-step1-submit]");
    const error = document.querySelector("[data-onboarding-start-date-error]");
    assert.equal(error.hidden, false);

    const day = document.querySelector("button[data-onboarding-day-value='2026-10-05']");
    assert.ok(day, "the picker rendered the month");
    day.click();
    assert.equal(error.hidden, true);
    assert.equal(document.querySelector("[data-onboarding-picker]").hasAttribute("aria-describedby"), false);
  } finally {
    dom.window.close();
  }
});

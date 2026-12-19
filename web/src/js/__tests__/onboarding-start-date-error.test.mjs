// Step 1's Next with no date picked: htmx sends from the form's own listener,
// so the refusal has to stop the request and show itself under the picker, not
// in the status line below the skip link (WEB-644 L3).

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

function beforeRequest(window, form, submitter) {
  const event = new window.CustomEvent("htmx:beforeRequest", {
    bubbles: true,
    cancelable: true,
    detail: { requestConfig: { triggeringEvent: { submitter } } },
  });
  return form.dispatchEvent(event);
}

test("Next with no date cancels the request and shows the error under the picker", async () => {
  const dom = await loadDOMWithScript(APP_BUNDLE, { html: onboardingPage("") });
  try {
    const { window } = dom;
    const document = window.document;
    const form = document.querySelector("form");
    const sent = beforeRequest(window, form, document.querySelector("[data-onboarding-step1-submit]"));

    assert.equal(sent, false, "the request is cancelled");
    const error = document.querySelector("[data-onboarding-start-date-error]");
    assert.equal(error.hidden, false);
    assert.equal(error.textContent, REQUIRED);
    assert.equal(document.querySelector("[data-onboarding-picker]").getAttribute("aria-describedby"), "onboarding-start-date-error");
    assert.equal(document.querySelector("#onboarding-step1-status").textContent, "", "no second copy below the skip link");
  } finally {
    dom.window.close();
  }
});

test("Skip with no date is sent, and a submit with a date clears nothing it should keep", async () => {
  const skipDom = await loadDOMWithScript(APP_BUNDLE, { html: onboardingPage("") });
  try {
    const document = skipDom.window.document;
    const sent = beforeRequest(skipDom.window, document.querySelector("form"), document.querySelector("[data-onboarding-skip-start]"));
    assert.equal(sent, true);
    assert.equal(document.querySelector("[data-onboarding-start-date-error]").hidden, true);
  } finally {
    skipDom.window.close();
  }

  const datedDom = await loadDOMWithScript(APP_BUNDLE, { html: onboardingPage("2026-10-05") });
  try {
    const document = datedDom.window.document;
    const sent = beforeRequest(datedDom.window, document.querySelector("form"), document.querySelector("[data-onboarding-step1-submit]"));
    assert.equal(sent, true);
    assert.equal(document.querySelector("[data-onboarding-picker]").hasAttribute("aria-describedby"), false);
  } finally {
    datedDom.window.close();
  }
});

test("the plain submit path shows the same inline error, and picking a day withdraws it", async () => {
  const dom = await loadDOMWithScript(APP_BUNDLE, { html: onboardingPage("") });
  try {
    const { window } = dom;
    const document = window.document;
    const form = document.querySelector("form");
    const submit = new window.Event("submit", { bubbles: true, cancelable: true });
    Object.defineProperty(submit, "submitter", { value: document.querySelector("[data-onboarding-step1-submit]") });
    form.dispatchEvent(submit);

    const error = document.querySelector("[data-onboarding-start-date-error]");
    assert.equal(submit.defaultPrevented, true);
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

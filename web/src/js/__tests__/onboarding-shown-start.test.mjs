// Step 1 names the stored start its page showed, so an outdated tab cannot
// replace a newer one. The page moves between steps without a reload: what it
// names follows its own accepted answers, and only those.

import test from "node:test";
import assert from "node:assert/strict";
import { readAppBundle, loadDOMWithScript, htmx4Detail } from "./_helpers.mjs";

const APP_BUNDLE = readAppBundle();

function onboardingPage(shown) {
  return `<!doctype html><html lang="en"><head><meta name="csrf-token" content="t"><title>Onboarding</title></head><body>
  <form action="/lang" data-language-switch-form><button type="submit" name="lang" value="de">DE</button></form>
  <section data-onboarding-flow data-initial-step="1" data-lang="en"
    data-min-date="2026-09-10" data-max-date="2026-10-20" data-last-period-start="">
    <div data-onboarding-panel="1">
      <form data-onboarding-form-step="1">
        <input type="hidden" name="day_form_account" value="account">
        <input type="hidden" name="shown_start" value="${shown}" data-onboarding-shown-start>
        <div data-onboarding-picker role="group">
          <input type="hidden" data-onboarding-start-date name="last_period_start" value="">
          <div data-onboarding-day-options></div>
        </div>
        <div id="onboarding-step1-status"></div>
      </form>
    </div>
    <div data-onboarding-panel="2" hidden></div>
  </section></body></html>`;
}

function send(window, fields) {
  const form = window.document.querySelector("form[data-onboarding-form-step='1']");
  const body = new window.URLSearchParams(fields);
  const fire = (name, extra) => {
    form.dispatchEvent(new window.CustomEvent(name, { bubbles: true, detail: htmx4Detail({ elt: form, request: { body }, ...extra }) }));
  };
  return {
    body,
    leave: () => fire("htmx:before:request", {}),
    answer: (successful) => fire("htmx:finally:request", { successful }),
  };
}

const shownValue = (window) => window.document.querySelector("[data-onboarding-shown-start]").value;

test("an accepted answer is what the page names next, a queued request included", async () => {
  const dom = await loadDOMWithScript(APP_BUNDLE, { html: onboardingPage("") });
  try {
    const { window } = dom;
    const first = send(window, { shown_start: "", last_period_start: "2026-10-05" });
    // Submitted while the first is on its way, so it read the old value.
    const second = send(window, { shown_start: "", last_period_start: "2026-10-01" });
    first.leave();
    assert.equal(first.body.get("shown_start"), "");
    first.answer(true);
    assert.equal(shownValue(window), "2026-10-05");

    second.leave();
    assert.equal(second.body.get("shown_start"), "2026-10-05");
    second.answer(true);
    assert.equal(shownValue(window), "2026-10-01");

    const later = send(window, { shown_start: "2026-10-01", last_period_start: "2026-10-01", skip_last_period: "1" });
    later.leave();
    later.answer(true);
    assert.equal(shownValue(window), "", "the skip leaves no start");
  } finally {
    dom.window.close();
  }
});

test("a refused or unanswered first step leaves the value as it was", async () => {
  const dom = await loadDOMWithScript(APP_BUNDLE, { html: onboardingPage("2026-10-02") });
  try {
    const { window } = dom;
    const refused = send(window, { shown_start: "2026-10-02", last_period_start: "2026-10-05" });
    refused.leave();
    refused.answer(false);
    assert.equal(shownValue(window), "2026-10-02");
  } finally {
    dom.window.close();
  }
});

test("changing the language keeps the value the page was opened with", async () => {
  const dom = await loadDOMWithScript(APP_BUNDLE, { html: onboardingPage("") });
  try {
    const { window } = dom;
    const { document } = window;
    window.htmx = { process() {} };
    // Another tab stored a start before this page asked for German.
    window.fetch = async () => ({ ok: true, text: async () => onboardingPage("2026-10-07") });
    document.querySelector("button[data-onboarding-day-value='2026-10-05']").click();
    const opened = document.querySelector("[data-onboarding-flow]");
    const submit = new window.Event("submit", { bubbles: true, cancelable: true });
    Object.defineProperty(submit, "submitter", { value: document.querySelector("button[name='lang']") });
    document.querySelector("[data-language-switch-form]").dispatchEvent(submit);
    await new Promise((resolve) => window.setTimeout(resolve, 20));

    assert.notEqual(document.querySelector("[data-onboarding-flow]"), opened, "the page was replaced");
    assert.equal(shownValue(window), "");
  } finally {
    dom.window.close();
  }
});

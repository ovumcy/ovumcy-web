// The day form asks whether a new cycle begins on the day. When the cycle starts
// moved since the page asked, the server refuses the whole save with 409: the
// answer goes back to unanswered, and everything else typed stays to be saved.

import test from "node:test";
import assert from "node:assert/strict";
import { readAppBundle, loadDOMWithScript, htmx4Detail } from "./_helpers.mjs";

const APP_BUNDLE = readAppBundle();
const KEY = "daylog.cycle_start_answer_outdated";
const TEXT = "Your cycle starts have changed.";
const FRAGMENT = `<div class="status-error" data-flash-key="${KEY}" data-flash-status="error">${TEXT}</div>`;

const FIELDS = `
  <input type="hidden" name="csrf_token" value="unit-test-token">
  <input type="hidden" name="shown_day" value="content.period.details">
  <input type="checkbox" name="is_period" value="true" data-period-toggle checked>
  <fieldset data-cycle-start-question data-period-fields>
    <input type="radio" name="cycle_start" value="true" data-cycle-start-answer="yes" data-disable-without-period="true">
    <input type="radio" name="cycle_start" value="false" data-cycle-start-answer="no" data-disable-without-period="true">
  </fieldset>
  <textarea id="notes" name="notes">rendered</textarea>
  <div class="save-status" aria-live="polite"></div>`;

const settle = () => new Promise((resolve) => setTimeout(resolve, 0));

test("a refused cycle-start answer is asked again and the rest is saved without it", async () => {
  const sent = [];
  const answers = [{ status: 409, text: FRAGMENT }];
  const dom = await loadDOMWithScript(APP_BUNDLE, {
    html: `<!doctype html><html><head><meta name="csrf-token" content="unit-test-token"></head><body><div data-dashboard-editor>
      <form hx-put="/api/v1/days/2026-08-12" data-save-feedback data-dashboard-save-form data-today-entry-exists="true"
        data-day-save-retry-label="Try again">${FIELDS}<div data-dashboard-autosave-indicator data-autosave-state="idle"></div></form>
      </div></body></html>`,
    beforeRun: (window) => {
      window.fetch = (_url, init = {}) => {
        if (init.method !== "PATCH") {
          return Promise.resolve({ ok: true, status: 200, headers: { get: () => null }, text: () => Promise.resolve("") });
        }
        sent.push(new URLSearchParams(String(init.body)));
        const answer = answers.shift() || { status: 200, text: "" };
        return Promise.resolve({
          ok: answer.status < 300,
          status: answer.status,
          headers: { get: () => null },
          text: () => Promise.resolve(answer.text),
        });
      };
    },
  });
  const { window } = dom;
  const { document } = window;
  const yes = document.querySelector("[data-cycle-start-answer='yes']");
  const answerYes = async () => {
    yes.checked = true;
    yes.dispatchEvent(new window.Event("change", { bubbles: true }));
    window.dispatchEvent(new window.Event("pagehide"));
    await settle();
  };
  try {
    const notes = document.querySelector("#notes");
    notes.value = "typed";
    notes.dispatchEvent(new window.Event("input", { bubbles: true }));
    await answerYes();
    assert.equal(sent[0].get("cycle_start"), "true", "the answer was sent");

    const notice = document.querySelector(".save-status [data-day-save-failed]");
    assert.ok(notice, "the refusal is shown");
    assert.equal(notice.querySelector("[data-notice-key]").textContent, TEXT);
    assert.equal(document.querySelectorAll("[data-cycle-start-answer]:checked").length, 0, "the question is open again");
    assert.equal(yes.disabled, false, "and can be answered");
    assert.equal(notes.value, "typed", "the entry stays in the form");

    notice.querySelector("[data-day-save-retry]").dispatchEvent(new window.MouseEvent("click", { bubbles: true, cancelable: true }));
    await settle();
    assert.equal(sent.length, 2, "the rest is saved");
    assert.equal(sent[1].get("notes"), "typed");
    assert.equal(sent[1].has("cycle_start"), false, "without the answer the server refused");

    await answerYes();
    assert.equal(sent.at(-1).get("cycle_start"), "true", "a new answer is sent anew");
  } finally {
    window.close();
  }
});

test("the calendar's day form reopens the question too", async () => {
  const dom = await loadDOMWithScript(APP_BUNDLE, {
    html: `<!doctype html><html><head><meta name="csrf-token" content="unit-test-token"></head><body><div id="day-editor">
      <form hx-put="/api/v1/days/2026-08-12" data-save-feedback data-day-editor-form data-day-save-retry-label="Try again">
      ${FIELDS}<button type="submit" data-save-button>Save</button></form></div></body></html>`,
  });
  const { window } = dom;
  const { document } = window;
  try {
    const form = document.querySelector("form");
    document.querySelector("[data-cycle-start-answer='yes']").checked = true;
    form.dispatchEvent(new window.CustomEvent("htmx:response:error", {
      bubbles: true,
      detail: htmx4Detail({ target: form.querySelector(".save-status"), elt: form, xhr: { status: 409, responseText: FRAGMENT } }),
    }));
    await settle();
    assert.ok(document.querySelector(`.save-status [data-notice-key='${KEY}']`), "the refusal is shown");
    assert.equal(document.querySelectorAll("[data-cycle-start-answer]:checked").length, 0, "the question is open again");
  } finally {
    window.close();
  }
});

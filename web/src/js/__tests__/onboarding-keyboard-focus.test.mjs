// The onboarding date picker's month is one Tab stop with arrow-key movement,
// like /calendar's (WEB-567). Before this every day was its own Tab stop, and
// since the grid is rebuilt on every selection, a keyboard pick dropped focus
// to the body.

import test from "node:test";
import assert from "node:assert/strict";
import { readAppBundle, loadDOMWithScript, htmx4Detail } from "./_helpers.mjs";

const APP_BUNDLE = readAppBundle();

// Today is 2026-10-20 (the latest day allowed) and the window opens on
// 2026-09-10, so October's 21st onwards and September's 1st-9th are closed.
function onboardingPage(selectedDate) {
  return `<!doctype html><html lang="en"><head></head><body>
  <section data-onboarding-flow data-initial-step="1" data-lang="en"
    data-min-date="2026-09-10" data-max-date="2026-10-20" data-last-period-start="${selectedDate}">
    <div data-onboarding-panel="1">
      <div data-onboarding-picker>
        <button type="button" data-onboarding-month-prev>prev</button>
        <span data-onboarding-month-title></span>
        <button type="button" data-onboarding-month-next>next</button>
        <div data-onboarding-weekdays aria-hidden="true"></div>
        <div data-onboarding-day-options></div>
        <p data-onboarding-selected-row aria-live="polite" hidden><span>Selected</span> <strong data-onboarding-selected-date></strong></p>
      </div>
      <input type="hidden" data-onboarding-start-date>
    </div>
    <div data-onboarding-panel="2" hidden></div>
  </section></body></html>`;
}

async function load(selectedDate = "") {
  return loadDOMWithScript(APP_BUNDLE, { html: onboardingPage(selectedDate) });
}

function cell(document, date) {
  return document.querySelector(`button[data-onboarding-day-value="${date}"]`);
}

function oct(day) {
  return `2026-10-${String(day).padStart(2, "0")}`;
}

function stops(document) {
  return [...document.querySelectorAll("button[data-onboarding-day-option]")].filter((button) => button.getAttribute("tabindex") === "0");
}

function key(window, element, name) {
  element.dispatchEvent(new window.KeyboardEvent("keydown", { key: name, bubbles: true, cancelable: true }));
}

test("the month is one Tab stop: today without a selection, the selected day with one", async () => {
  for (const [selected, tabStop] of [["", oct(20)], [oct(5), oct(5)]]) {
    const dom = await load(selected);
    try {
      const document = dom.window.document;
      assert.deepEqual(stops(document), [cell(document, tabStop)], `selected=${selected || "none"}`);
      assert.equal(
        document.querySelectorAll("button[data-onboarding-day-option]:not([tabindex='-1'])").length,
        1,
        "every other day is out of the Tab order",
      );
    } finally {
      dom.window.close();
    }
  }
});

test("arrow keys move by day and by week, skip closed days and stop at the month's edges", async () => {
  const dom = await load(oct(5));
  try {
    const { window } = dom;
    const document = window.document;
    cell(document, oct(5)).focus();

    key(window, cell(document, oct(5)), "ArrowRight");
    assert.equal(document.activeElement, cell(document, oct(6)));
    key(window, cell(document, oct(6)), "ArrowLeft");
    assert.equal(document.activeElement, cell(document, oct(5)));
    key(window, cell(document, oct(5)), "ArrowDown");
    assert.equal(document.activeElement, cell(document, oct(12)));
    key(window, cell(document, oct(12)), "ArrowUp");
    assert.equal(document.activeElement, cell(document, oct(5)));
    key(window, cell(document, oct(5)), "ArrowUp");
    assert.equal(document.activeElement, cell(document, oct(5)), "nothing lies a week before the 5th");
    key(window, cell(document, oct(15)), "ArrowDown");
    assert.equal(document.activeElement, cell(document, oct(5)), "the closed 22nd and 29th are skipped and nothing open lies past them");

    cell(document, oct(1)).focus();
    key(window, cell(document, oct(1)), "ArrowLeft");
    assert.equal(document.activeElement, cell(document, oct(1)), "the month's first day is its edge");
    key(window, cell(document, oct(1)), "ArrowRight");
    assert.deepEqual(stops(document), [cell(document, oct(2))], "the Tab stop follows focus");
  } finally {
    dom.window.close();
  }
});

test("a modified arrow key is left to the browser", async () => {
  const dom = await load(oct(5));
  try {
    const { window } = dom;
    const document = window.document;
    const day = cell(document, oct(5));
    day.focus();
    const event = new window.KeyboardEvent("keydown", { key: "ArrowRight", shiftKey: true, bubbles: true, cancelable: true });
    day.dispatchEvent(event);
    assert.equal(event.defaultPrevented, false);
    assert.equal(document.activeElement, day);
  } finally {
    dom.window.close();
  }
});

test("picking a day from the keyboard keeps focus on it after the grid is rebuilt", async () => {
  const dom = await load(oct(5));
  try {
    const { window } = dom;
    const document = window.document;
    const before = cell(document, oct(5));
    before.focus();
    key(window, before, "ArrowRight");
    key(window, cell(document, oct(6)), "ArrowRight");
    cell(document, oct(7)).click();

    const picked = cell(document, oct(7));
    assert.notEqual(picked, before, "the grid was rebuilt");
    assert.equal(picked.getAttribute("aria-pressed"), "true");
    assert.equal(document.activeElement, picked);
    assert.deepEqual(stops(document), [picked]);
  } finally {
    dom.window.close();
  }
});

test("the arrowed-to day keeps focus and the Tab stop across a swap; a pick hands it to the selection", async () => {
  const dom = await load(oct(5));
  try {
    const { window } = dom;
    const document = window.document;
    cell(document, oct(5)).focus();
    key(window, cell(document, oct(5)), "ArrowDown");
    document.body.dispatchEvent(new window.CustomEvent("htmx:after:swap", { detail: htmx4Detail({ target: document.body, successful: true }), bubbles: true }));
    assert.equal(document.activeElement, cell(document, oct(12)));
    assert.deepEqual(stops(document), [cell(document, oct(12))]);

    cell(document, oct(3)).click();
    assert.deepEqual(stops(document), [cell(document, oct(3))]);
    assert.equal(document.activeElement, cell(document, oct(3)));
  } finally {
    dom.window.close();
  }
});

test("a month change leaves focus on the month button and puts the Tab stop on the first open day", async () => {
  const dom = await load("");
  try {
    const { window } = dom;
    const document = window.document;
    const previous = document.querySelector("[data-onboarding-month-prev]");
    previous.focus();
    previous.click();
    assert.equal(document.activeElement, previous);
    assert.deepEqual(stops(document), [cell(document, "2026-09-10")]);
  } finally {
    dom.window.close();
  }
});

// What the journal counts as not yet saved (52b-day-save-state.js), read from what
// the page does: whether it moves to the new day, asks before leaving, or sends.

import test from "node:test";
import assert from "node:assert/strict";
import { readAppBundle, loadDOMWithScript } from "./_helpers.mjs";

const APP_BUNDLE = readAppBundle();
const DAY = "2026-08-12";
const DAY_URL = `/api/v1/days/${DAY}`;
const BEFORE_MIDNIGHT = new Date(2026, 7, 12, 23, 58).getTime();
const AFTER_MIDNIGHT = new Date(2026, 7, 13, 0, 1).getTime();
const AUTOSAVE_WAIT_MS = 2000;
const RELOAD_REPORT = "Not implemented: navigation to another Document";

const dashboard = ({ entryExists }) => `<!doctype html><html><head><meta name="csrf-token" content="t"></head><body>
  <div data-dashboard-editor>
    <form hx-put="${DAY_URL}" hx-target="#save-status" data-save-feedback data-dashboard-save-form
      data-dashboard-date="${DAY}" data-today-entry-exists="${entryExists}"
      data-autosave-clear-url="${DAY_URL}?source=dashboard" data-autosave-undo="Undo"
      data-autosave-saving="Saving..." data-autosave-saved="Saved">
      <input type="hidden" name="csrf_token" value="t">
      <input type="text" name="notes" value="">
      <div id="save-status" class="save-status"></div>
      <div data-dashboard-autosave-indicator data-autosave-state="idle"></div>
    </form>
  </div></body></html>`;

/** The journal with its clock, its timers and the answers to its saves in hand. */
async function open({ entryExists = true } = {}) {
  const clock = { now: BEFORE_MIDNIGHT };
  const reloads = [];
  const saves = [];
  const timers = new Map();
  const dom = await loadDOMWithScript(APP_BUNDLE, {
    html: dashboard({ entryExists }),
    beforeRun: (window) => {
      const RealDate = window.Date;
      window.Date = class extends RealDate {
        constructor(...args) {
          super(...(args.length ? args : [clock.now]));
        }
        static now() {
          return clock.now;
        }
      };
      const report = window._settings.virtualConsole;
      const emit = report.emit.bind(report);
      report.emit = (type, error, ...rest) =>
        type === "jsdomError" && error.message === RELOAD_REPORT ? reloads.push(DAY) > 0 : emit(type, error, ...rest);
      window.setTimeout = (run, delay) => {
        const id = timers.size + 1;
        timers.set(id, { run, delay });
        return id;
      };
      window.clearTimeout = (id) => timers.delete(id);
      window.fetch = (url, init = {}) =>
        new Promise((resolve, reject) => {
          if (!init.method || init.method === "GET") {
            resolve({ ok: false, status: 503, headers: { get: () => null }, text: async () => "" });
            return;
          }
          saves.push({
            method: init.method,
            body: new URLSearchParams(init.body),
            answer: async (status) => {
              resolve({ ok: status < 400, status, headers: { get: () => null }, text: async () => "" });
              await settle();
            },
            lose: async () => {
              reject(new TypeError("Failed to fetch"));
              await settle();
            },
          });
        });
    },
  });
  const { window } = dom;
  const { document } = window;
  const form = document.querySelector("[data-dashboard-save-form]");
  const notes = form.querySelector("[name=notes]");
  return {
    form,
    notes,
    saves,
    reloads,
    type(value) {
      notes.value = value;
      notes.dispatchEvent(new window.Event("input", { bubbles: true }));
    },
    async wait() {
      const due = [...timers].filter(([, timer]) => timer.delay === AUTOSAVE_WAIT_MS);
      due.forEach(([id, timer]) => {
        timers.delete(id);
        timer.run();
      });
      await settle();
      return due.length;
    },
    /** Enter in the note; true when htmx would have sent the form. */
    async enter() {
      let reached = false;
      const htmx = () => {
        reached = true;
      };
      form.addEventListener("submit", htmx);
      const submit = new window.Event("submit", { bubbles: true, cancelable: true });
      form.dispatchEvent(submit);
      form.removeEventListener("submit", htmx);
      assert.equal(submit.defaultPrevented, true, "the browser does not leave the page");
      await settle();
      return reached;
    },
    async undo() {
      form.querySelector("[data-dashboard-autosave-undo]").click();
      await settle();
    },
    async midnight() {
      clock.now = AFTER_MIDNIGHT;
      document.dispatchEvent(new window.Event("visibilitychange"));
      await settle();
      return reloads.length;
    },
    asksBeforeLeaving() {
      const leave = new window.Event("beforeunload", { cancelable: true });
      window.dispatchEvent(leave);
      return leave.defaultPrevented;
    },
    indicator: () => form.querySelector("[data-dashboard-autosave-indicator]").getAttribute("data-autosave-state"),
  };
}

const settle = () => new Promise((resolve) => setTimeout(resolve, 0));

for (const [label, end] of [
  ["refused", (save) => save.answer(500)],
  ["lost", (save) => save.lose()],
]) {
  test(`a ${label} save is not sent again by itself`, async () => {
    const page = await open();
    page.type("typed");
    await page.wait();
    await end(page.saves[0]);

    assert.equal(await page.wait(), 0, "no save is waiting");
    assert.equal(page.saves.length, 1);
    assert.equal(page.notes.value, "typed");
    assert.equal(page.asksBeforeLeaving(), true);
    assert.equal(await page.midnight(), 0);
  });
}

for (const [label, end] of [
  ["refused", (save) => save.answer(500)],
  ["lost", (save) => save.lose()],
]) {
  test(`after a ${label} save sent with Enter the text counts as not saved`, async () => {
    const page = await open();
    page.type("typed");
    assert.equal(await page.enter(), false, "the journal's own save sends it");
    assert.equal(page.saves.length, 1, "without the usual wait");
    assert.equal(page.indicator(), "saving");
    await end(page.saves[0]);

    assert.equal(page.indicator(), "error");
    assert.equal(page.notes.value, "typed");
    assert.equal(page.asksBeforeLeaving(), true);
    assert.equal(await page.midnight(), 0, "the page stays on the day of the text");

    await page.enter();
    await page.saves[1].answer(200);
    assert.equal(page.saves[1].body.get("notes"), "typed");
    assert.equal(page.asksBeforeLeaving(), false, "the accepted save settles the earlier one");
    assert.equal(await page.midnight(), 1, "nothing holds the page any more");
  });
}

test("Enter in an untouched journal sends nothing and says nothing", async () => {
  const page = await open();
  assert.equal(await page.enter(), false);
  assert.equal(page.saves.length, 0);
  assert.equal(page.indicator(), "idle");
});

test("Enter on newer text sends it once the open save is answered, and says saved only then", async () => {
  const page = await open();
  page.type("first");
  await page.enter();
  page.type("second");
  await page.enter();
  assert.equal(page.saves.length, 1);
  await page.saves[0].answer(200);
  assert.equal(page.saves.length, 2, "without the usual wait");
  assert.equal(page.saves[1].body.get("notes"), "second");
  assert.equal(page.saves[1].body.get("base_notes"), "first");
  assert.equal(page.indicator(), "saving");
  await page.saves[1].answer(200);
  assert.equal(page.indicator(), "saved");
});

test("a second Enter on the same text adds no save", async () => {
  const page = await open();
  page.type("typed");
  await page.enter();
  await page.enter();
  await page.saves[0].answer(200);
  assert.equal(page.indicator(), "saved");
  assert.equal(await page.wait(), 0);
  assert.equal(page.saves.length, 1);
});

test("newer text waits for the person when the open save is refused", async () => {
  const page = await open();
  page.type("first");
  await page.enter();
  page.type("second");
  await page.enter();
  await page.saves[0].answer(500);
  assert.equal(page.saves.length, 1);
  assert.equal(page.indicator(), "error");
  assert.equal(page.asksBeforeLeaving(), true);
});

test("text put back while its save is open still asks before leaving", async () => {
  const page = await open();
  page.type("typed");
  await page.wait();
  page.type("");
  assert.equal(page.asksBeforeLeaving(), true, "the open save may store the older text");
});

test("the page stays on its day while an undo is being deleted, and after it was refused", async () => {
  const page = await open({ entryExists: false });
  page.type("typed");
  await page.wait();
  await page.saves[0].answer(200);
  await page.undo();
  assert.equal(page.saves[1].method, "DELETE");
  assert.equal(await page.midnight(), 0, "the delete is on the wire");
  await page.saves[1].answer(500);
  assert.equal(await page.midnight(), 0, "the refusal is on the screen");
});

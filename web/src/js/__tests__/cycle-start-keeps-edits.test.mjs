// The answer to a cycle-start mark, and to a goal switch, reloads the page. What
// the day form beside the control holds unsaved goes out first, through that
// form's own save, and the reloading request follows only a save that succeeded.
//
// htmx is not loaded here: a submit that reaches the document unprevented is the
// request htmx would send, and the test answers it with htmx's own events.

import test from "node:test";
import assert from "node:assert/strict";
import { readAppBundle, loadDOMWithScript, htmx4Detail } from "./_helpers.mjs";

const APP_BUNDLE = readAppBundle();
const DAY = "2026-08-12";

const calendarPage = ({ editorDay = DAY } = {}) => `<!doctype html><html><body>
  <div id="day-editor">
    <form id="day" hx-put="/api/v1/days/${editorDay}" hx-target="#calendar-save-status" data-save-feedback
      data-day-editor-form data-day-editor-date="${editorDay}">
      <input type="hidden" name="csrf_token" value="t">
      <input type="text" name="notes" value="">
      <button type="submit" data-save-button>Save</button>
      <div id="calendar-save-status" class="save-status"></div>
    </form>
    <form id="mark" data-cycle-start-confirm-form data-day-cycle-start-form data-day-cycle-start-date="${DAY}">
      <button type="submit">Mark</button>
    </form>
  </div></body></html>`;

const dashboardPage = ({ entryExists = true } = {}) => `<!doctype html><html><body>
  <form id="goal" data-usage-goal-quick-switch-form><button type="submit">Goal</button></form>
  <div data-dashboard-editor>
    <form id="day" hx-put="/api/v1/days/${DAY}" hx-target="#save-status" data-save-feedback data-dashboard-save-form
      data-today-entry-exists="${entryExists}" data-autosave-undo="Undo" data-autosave-clear-url="/api/v1/days/${DAY}?source=dashboard">
      <input type="hidden" name="csrf_token" value="t">
      <input type="text" name="notes" value="">
      <div id="save-status" class="save-status"></div>
      <div data-dashboard-autosave-indicator data-autosave-state="idle"></div>
    </form>
    <form id="mark" data-cycle-start-confirm-form data-dashboard-cycle-start-form data-dashboard-date="${DAY}">
      <button type="submit" data-dashboard-cycle-start-button>Mark</button>
    </form>
  </div></body></html>`;

async function open(html) {
  const dom = await loadDOMWithScript(APP_BUNDLE, {
    html,
    beforeRun: (window) => {
      window.HTMLFormElement.prototype.requestSubmit = function () {
        this.dispatchEvent(new window.Event("submit", { bubbles: true, cancelable: true }));
      };
    },
  });
  const { document } = dom.window;
  const sent = [];
  document.addEventListener("submit", (event) => {
    if (!event.defaultPrevented) {
      sent.push(event.target.id);
    }
    event.preventDefault();
  });
  return {
    window: dom.window,
    sent,
    day: document.getElementById("day"),
    note: document.querySelector("[name=notes]"),
    press: (id) => document.getElementById(id).requestSubmit(),
  };
}

const settle = () => new Promise((resolve) => setTimeout(resolve, 0));

function type(page, value) {
  page.note.value = value;
  page.note.dispatchEvent(new page.window.Event("input", { bubbles: true }));
}

/** Puts the day save on the wire as htmx does; the returned call answers it. */
function sendDaySave(page) {
  const body = new page.window.FormData(page.day);
  const detail = htmx4Detail({ elt: page.day, request: { method: "PUT", body } });
  const fire = (name) => page.day.dispatchEvent(new page.window.CustomEvent(name, { detail, bubbles: true }));
  fire("htmx:config:request");
  page.day.classList.add("htmx-request");
  return (answer) => {
    const { status, response, text } = htmx4Detail({ elt: page.day, ...answer }).ctx;
    Object.assign(detail.ctx, { status, response, text });
    fire("htmx:finally:request");
    page.day.classList.remove("htmx-request");
  };
}

const SAVED = { xhr: { status: 200, responseText: "" } };

test("a mark beside an untouched day form goes out at once", async () => {
  const page = await open(calendarPage());
  page.press("mark");
  assert.deepEqual(page.sent, ["mark"]);
});

test("a mark for another day than the open form's leaves that form alone", async () => {
  const page = await open(calendarPage({ editorDay: "2026-08-01" }));
  type(page, "typed");
  page.press("mark");
  assert.deepEqual(page.sent, ["mark"]);
});

test("typed edits are saved first, once, and a second press adds nothing", async () => {
  const page = await open(calendarPage());
  type(page, "typed");
  page.press("mark");
  page.press("mark");
  await settle();
  assert.deepEqual(page.sent, ["day"]);
  const answer = sendDaySave(page);
  await settle();
  assert.deepEqual(page.sent, ["day"], "the mark waits for the answer");
  answer(SAVED);
  await settle();
  assert.deepEqual(page.sent, ["day", "mark"]);
});

test("text typed while the save runs is saved before the mark", async () => {
  const page = await open(calendarPage());
  type(page, "typed");
  page.press("mark");
  await settle();
  const first = sendDaySave(page);
  type(page, "typed, and more");
  first(SAVED);
  await settle();
  assert.deepEqual(page.sent, ["day", "day"]);
  sendDaySave(page)(SAVED);
  await settle();
  assert.deepEqual(page.sent, ["day", "day", "mark"]);
});

test("a mark pressed while Save is on the wire waits for its answer", async () => {
  const page = await open(calendarPage());
  type(page, "typed");
  const answer = sendDaySave(page);
  page.press("mark");
  await settle();
  assert.deepEqual(page.sent, []);
  answer(SAVED);
  await settle();
  assert.deepEqual(page.sent, ["mark"], "nothing is saved twice");
});

for (const [label, answer] of [
  ["a refusal", { xhr: { status: 409, responseText: "" }, successful: false }],
  ["a dropped connection", { successful: false }],
]) {
  test(`${label} holds the mark, and the next press saves again`, async () => {
    const page = await open(calendarPage());
    type(page, "typed");
    page.press("mark");
    await settle();
    sendDaySave(page)(answer);
    await settle();
    assert.deepEqual(page.sent, ["day"]);
    assert.equal(page.note.value, "typed");

    page.press("mark");
    await settle();
    sendDaySave(page)(SAVED);
    await settle();
    assert.deepEqual(page.sent, ["day", "day", "mark"]);
  });
}

const withNotice = (name) => (name === "X-Ovumcy-Notice" ? "Long%20period" : null);

test("a save answered with a warning holds the mark until the next press", async () => {
  const page = await open(calendarPage());
  type(page, "typed");
  page.press("mark");
  await settle();
  sendDaySave(page)({ xhr: { status: 200, responseText: "", getResponseHeader: withNotice } });
  await settle();
  assert.deepEqual(page.sent, ["day"]);
  page.press("mark");
  assert.deepEqual(page.sent, ["day", "mark"], "the text is saved, so nothing is saved again");
});

test("a form the browser refuses sends neither the save nor the mark", async () => {
  const page = await open(calendarPage());
  type(page, "typed");
  page.note.setCustomValidity("no");
  page.press("mark");
  await settle();
  assert.deepEqual(page.sent, []);

  page.note.setCustomValidity("");
  page.press("mark");
  await settle();
  assert.deepEqual(page.sent, ["day"], "the refused press does not block the next one");
});

/** Answers each day save with the next of `answers`, then with a plain success. */
function answerSaves(page, answers = []) {
  const saves = [];
  page.window.fetch = async (url, init) => {
    if ((init?.method ?? "GET") === "GET") {
      return { ok: false, status: 503, headers: { get: () => null }, text: async () => "" };
    }
    saves.push(`${init.method} ${url}`);
    const { ok = true, get = () => null, after = null } = answers.shift() ?? {};
    await after;
    return { ok, status: ok ? 200 : 500, headers: { get }, text: async () => "" };
  };
  return saves;
}

for (const control of ["mark", "goal"]) {
  test(`the dashboard saves its journal before the ${control} request`, async () => {
    const page = await open(dashboardPage());
    const saves = answerSaves(page);
    type(page, "typed");
    page.press(control);
    page.press(control);
    assert.deepEqual(page.sent, []);
    await settle();
    assert.equal(saves.length, 1);
    assert.deepEqual(page.sent, [control]);
  });

  test(`a failed journal save, or one with a warning, holds the ${control} request`, async () => {
    const page = await open(dashboardPage());
    const saves = answerSaves(page, [{ ok: false }, { get: withNotice }]);
    type(page, "typed");
    page.press(control);
    await settle();
    assert.deepEqual(page.sent, [], "refused");
    page.press(control);
    await settle();
    assert.deepEqual(page.sent, [], "saved with a warning");
    page.press(control);
    await settle();
    assert.deepEqual(page.sent, [control]);
    assert.equal(saves.length, 2);
  });

  test(`an untouched dashboard sends the ${control} request alone`, async () => {
    const page = await open(dashboardPage());
    const saves = answerSaves(page);
    page.press(control);
    assert.deepEqual(page.sent, [control]);
    assert.deepEqual(saves, []);
  });
}

test("a warning from an earlier save does not hold a mark pressed during an undo", async () => {
  const page = await open(dashboardPage({ entryExists: false }));
  let answerUndo;
  const undone = new Promise((resolve) => {
    answerUndo = resolve;
  });
  const saves = answerSaves(page, [{ get: withNotice }, { after: undone }]);
  type(page, "typed");
  page.press("mark");
  await settle();
  assert.deepEqual(page.sent, [], "the first save comes back with a warning");

  page.day.querySelector("[data-dashboard-autosave-undo]").click();
  page.press("mark");
  await settle();
  assert.match(saves.at(-1), /^DELETE /);
  assert.deepEqual(page.sent, [], "the mark waits for the undo");
  answerUndo();
  await settle();
  assert.deepEqual(page.sent, ["mark"]);
});

// The answer that reloads the page is waved through without the leave question
// only for what its request left with.
for (const typedSince of [false, true]) {
  test(`a reloading answer asks about text typed since its request left (typed: ${typedSince})`, async () => {
    const page = await open(calendarPage());
    const mark = page.window.document.getElementById("mark");
    const xhr = { status: 204, responseText: "", getResponseHeader: (name) => (name === "HX-Refresh" ? "true" : null) };
    const detail = htmx4Detail({ elt: mark });
    const fire = (name) => mark.dispatchEvent(new page.window.CustomEvent(name, { detail, bubbles: true }));

    fire("htmx:config:request");
    if (typedSince) {
      type(page, "typed while the mark ran");
    }
    Object.assign(detail.ctx, htmx4Detail({ elt: mark, xhr }).ctx, { request: detail.ctx.request, ovumcyDayDraft: detail.ctx.ovumcyDayDraft });
    fire("htmx:before:response");

    const leave = new page.window.Event("beforeunload", { cancelable: true });
    page.window.dispatchEvent(leave);
    assert.equal(leave.defaultPrevented, typedSince);
  });
}

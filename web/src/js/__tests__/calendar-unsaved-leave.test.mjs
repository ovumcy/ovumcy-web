// Leaving a calendar day with unsaved edits asks first, through the question the
// settings cards ask. The way out itself is watched here as the click or submit
// that reaches the page's own handlers: a held one never does.

import test from "node:test";
import assert from "node:assert/strict";

import { htmx4Detail, loadDOMWithScript, readAppBundle } from "./_helpers.mjs";

const APP_BUNDLE = readAppBundle();
const DAY = "2026-08-12";
const OTHER_DAY = "2026-08-13";
const URL_AT = `https://ovumcy.test/calendar?month=2026-08&day=${DAY}`;

const PAGE = `<!doctype html><html lang="en"><body data-confirm-cancel="Cancel" data-confirm-delete="Delete">
  <a id="link" href="/calendar?month=2026-09">Next</a>
  <a id="skip" href="#main">Skip</a>
  <a id="tab" href="/login" target="_blank">Sign in</a>
  <form id="logout" action="/logout" method="post" data-confirm="Sign out?" data-confirm-accept="Sign out"><button type="submit">Out</button></form>
  <div data-calendar-view data-selected-date="${DAY}">
    <section id="calendar-grid-panel">
      <button type="button" data-day="${DAY}">12</button>
      <button type="button" data-day="${OTHER_DAY}">13</button>
    </section>
    <aside id="day-editor">
      <form id="day" hx-put="/api/v1/days/${DAY}" data-save-feedback data-day-editor-form data-day-editor-date="${DAY}"
        data-settings-unsaved-prompt="Unsaved day" data-settings-unsaved-accept="Leave" data-settings-unsaved-cancel="Stay">
        <input type="hidden" name="csrf_token" value="t">
        <textarea name="notes">stored</textarea>
        <input type="radio" name="cycle_start" value="true">
        <input type="text" name="bbt" value="36.6" data-temperature-input data-temperature-min="34" data-temperature-max="43">
        <button type="button" id="cancel" data-day-editor-cancel>Cancel</button>
      </form>
      <form id="delete" hx-delete="/api/v1/days/${DAY}"><button type="submit">Delete</button></form>
    </aside>
  </div>
  <div id="confirm-modal" class="hidden" aria-hidden="true">
    <p id="confirm-modal-message"></p>
    <button id="confirm-modal-cancel" type="button"></button>
    <button id="confirm-modal-accept" type="button"></button>
  </div></body></html>`;

const settle = () => new Promise((resolve) => setTimeout(resolve, 0));

async function open(t) {
  const dom = await loadDOMWithScript(APP_BUNDLE, { html: PAGE, url: URL_AT });
  t.after(() => dom.window.close());
  const { document } = dom.window;
  const byId = (id) => document.getElementById(id);
  const left = [];
  document.addEventListener("click", (event) => {
    const day = event.target.closest("button[data-day]");
    if (day) {
      left.push(day.getAttribute("data-day"));
    }
  });
  dom.window.addEventListener("submit", (event) => {
    if (!event.defaultPrevented) {
      left.push(event.target.id);
    }
    event.preventDefault();
  });
  return {
    dom,
    document,
    left,
    byId,
    day: byId("day"),
    dayButton: (date) => document.querySelector(`button[data-day="${date}"]`),
    asked: () => (byId("confirm-modal").classList.contains("hidden") ? "" : byId("confirm-modal-message").textContent),
    async answer(id) {
      byId(id).click();
      await settle();
    },
    type(name, value) {
      const field = document.querySelector(`#day [name="${name}"]`);
      field.value = value;
      field.dispatchEvent(new dom.window.Event("input", { bubbles: true }));
      return field;
    },
    /** Whether the browser's own prompt would come up. */
    unloadAsks() {
      const event = new dom.window.Event("beforeunload", { cancelable: true });
      dom.window.dispatchEvent(event);
      return event.defaultPrevented;
    },
  };
}

const STAY = "confirm-modal-cancel";
const LEAVE = "confirm-modal-accept";

test("an untouched day is left without a question", async (t) => {
  const page = await open(t);
  page.dayButton(OTHER_DAY).click();
  page.byId("delete").requestSubmit();
  assert.equal(page.asked(), "");
  assert.deepEqual(page.left, [OTHER_DAY, "delete"]);
  assert.equal(page.unloadAsks(), false);
});

test("another day opens only after the question, once", async (t) => {
  const page = await open(t);
  const note = page.type("notes", "typed");
  const address = page.dom.window.location.href;

  page.dayButton(OTHER_DAY).click();
  assert.equal(page.asked(), "Unsaved day");
  await page.answer(STAY);
  assert.deepEqual(page.left, []);
  assert.equal(note.value, "typed");
  assert.equal(page.dom.window.location.href, address);
  assert.equal(page.document.querySelector("[data-calendar-view]").getAttribute("data-selected-date"), DAY);

  page.dayButton(OTHER_DAY).click();
  await page.answer(LEAVE);
  assert.deepEqual(page.left, [OTHER_DAY]);
  assert.equal(page.document.querySelector("[data-calendar-view]").getAttribute("data-selected-date"), OTHER_DAY);
  assert.equal(page.asked(), "");
});

test("a link out asks; one that keeps the page does not", async (t) => {
  const page = await open(t);
  page.type("notes", "typed");
  for (const id of ["skip", "tab"]) {
    page.byId(id).click();
    assert.equal(page.asked(), "", id);
  }
  page.byId("link").click();
  assert.equal(page.asked(), "Unsaved day");
  await page.answer(STAY);
  assert.equal(page.unloadAsks(), true, "staying keeps the guard up");
  page.byId("link").click();
  // jsdom follows a fragment only, which is enough to see where Leave goes.
  page.byId("link").setAttribute("href", "#followed");
  await page.answer(LEAVE);
  assert.equal(page.dom.window.location.hash, "#followed");
  assert.equal(page.unloadAsks(), false, "the browser does not ask the same thing again");
  assert.equal(page.unloadAsks(), true, "the answer was for one leave");
});

test("sign-out asks about the day, then its own question, and keeps the text when called off", async (t) => {
  const page = await open(t);
  const note = page.type("notes", "typed");
  page.byId("logout").requestSubmit();
  assert.equal(page.asked(), "Unsaved day");
  await page.answer(LEAVE);
  assert.equal(page.asked(), "Sign out?");
  await page.answer(STAY);
  assert.equal(note.value, "typed");
  assert.equal(page.unloadAsks(), true, "the day is still guarded");

  page.byId("logout").requestSubmit();
  await page.answer(LEAVE);
  await page.answer(LEAVE);
  assert.deepEqual(page.left, ["logout"]);
  assert.equal(page.asked(), "");
  assert.equal(page.unloadAsks(), false);
});

test("the inline cycle-start answer counts as an edit", async (t) => {
  const page = await open(t);
  page.document.querySelector("#day [name=cycle_start]").checked = true;
  page.dayButton(OTHER_DAY).click();
  assert.equal(page.asked(), "Unsaved day");
});

test("a temperature the page only reformats is no edit", async (t) => {
  const page = await open(t);
  const field = page.type("bbt", "36.60");
  field.dispatchEvent(new page.dom.window.Event("blur"));
  assert.equal(field.value, "36.6");
  page.dayButton(OTHER_DAY).click();
  assert.equal(page.asked(), "");
});

/** Puts the day save on the wire as htmx does; the returned call answers it. */
function sendDaySave(page) {
  const body = new page.dom.window.FormData(page.day);
  const detail = htmx4Detail({ elt: page.day, request: { method: "PUT", body } });
  const fire = (name) => page.day.dispatchEvent(new page.dom.window.CustomEvent(name, { detail, bubbles: true }));
  fire("htmx:config:request");
  fire("htmx:before:request");
  page.day.classList.add("htmx-request");
  return (answer) => {
    const { status, response, text } = htmx4Detail({ elt: page.day, ...answer }).ctx;
    Object.assign(detail.ctx, { status, response, text });
    if (answer.reload) {
      fire("htmx:before:response");
      return;
    }
    fire("htmx:finally:request");
    page.day.classList.remove("htmx-request");
  };
}

test("a saved day asks nothing, a refused one asks", async (t) => {
  const page = await open(t);
  page.type("notes", "typed");
  sendDaySave(page)({ xhr: { status: 500, responseText: "" } });
  assert.equal(page.unloadAsks(), true);
  sendDaySave(page)({ xhr: { status: 200, responseText: "" } });
  assert.equal(page.unloadAsks(), false);
  page.dayButton(OTHER_DAY).click();
  assert.equal(page.asked(), "");
});

test("a reload the server asked for is not questioned", async (t) => {
  const page = await open(t);
  page.type("notes", "typed");
  const answer = sendDaySave(page);
  page.type("notes", "typed, and more");
  answer({
    reload: true,
    xhr: { status: 200, responseText: "", getResponseHeader: (name) => (name === "HX-Refresh" ? "true" : null) },
  });
  assert.equal(page.unloadAsks(), false);
});

// The day panel takes only the answer to the newest request for it, and never
// over text typed since that request left without asking.

import test from "node:test";
import assert from "node:assert/strict";

import { htmx4Detail, loadDOMWithScript, readAppBundle } from "./_helpers.mjs";

const APP_BUNDLE = readAppBundle();
const [A, B, C] = ["2026-08-12", "2026-08-13", "2026-08-14"];

const PAGE = `<!doctype html><html lang="en"><body>
  <div data-calendar-view data-selected-date="${A}">
    <section id="calendar-grid-panel">
      <button type="button" data-day="${A}">12</button>
      <button type="button" data-day="${B}">13</button>
      <button type="button" data-day="${C}">14</button>
    </section>
    <aside id="day-editor">
      <form id="delete" data-day-delete-form data-day-delete-date="${A}"></form>
      <form id="day" data-day-editor-form data-day-editor-date="${A}"
        data-settings-unsaved-prompt="Unsaved day" data-settings-unsaved-accept="Leave" data-settings-unsaved-cancel="Stay">
        <textarea name="notes">stored</textarea>
      </form>
    </aside>
  </div>
  <div id="confirm-modal" class="hidden" aria-hidden="true">
    <p id="confirm-modal-message"></p>
    <button id="confirm-modal-cancel" type="button"></button>
    <button id="confirm-modal-accept" type="button"></button>
  </div></body></html>`;

const settle = () => new Promise((resolve) => setTimeout(resolve, 0));

async function open(t) {
  const dom = await loadDOMWithScript(APP_BUNDLE, { html: PAGE, url: `https://ovumcy.test/calendar?day=${A}` });
  t.after(() => dom.window.close());
  const { window } = dom;
  const { document } = window;
  const panel = document.getElementById("day-editor");
  const notes = panel.querySelector("[name=notes]");
  const asked = [];
  window.htmx = { ajax: (...args) => asked.push(args) };
  // htmx 4's order: config:request for every trigger; before:request only for a
  // request that goes out (not one it holds, drops or has declined); then
  // before:swap and finally:request.
  function trigger(elt, request) {
    const detail = htmx4Detail({ elt, target: panel, request });
    const fire = (name) =>
      elt.dispatchEvent(new window.CustomEvent(name, { bubbles: true, cancelable: true, detail }));
    fire("htmx:config:request");
    return {
      send: () => fire("htmx:before:request"),
      /** True if the panel took the answer. */
      swap: () => fire("htmx:before:swap"),
      finish: () => fire("htmx:finally:request"),
      fail() {
        detail.ctx.status = "error: TypeError: Failed to fetch";
        fire("htmx:finally:request");
      },
    };
  }
  function click(date) {
    const button = document.querySelector(`button[data-day="${date}"]`);
    button.click();
    return trigger(button, { method: "GET", action: `/calendar/day/${date}` });
  }
  /** A day request that goes out at once; the returned call answers it. */
  function request(date) {
    const sent = click(date);
    sent.send();
    return sent.swap;
  }
  return {
    window,
    notes,
    asked,
    request,
    click,
    remove: () => trigger(document.getElementById("delete"), { method: "DELETE", action: `/api/v1/days/${A}` }),
    modal: () => document.getElementById("confirm-modal"),
    selected: () => document.querySelector("[data-calendar-view]").getAttribute("data-selected-date"),
    async choose(id) {
      document.getElementById(id).click();
      await settle();
    },
    type() {
      notes.value = "typed";
      notes.dispatchEvent(new window.Event("input", { bubbles: true }));
    },
  };
}

test("an answer older than the newest request does not replace the panel", async (t) => {
  const page = await open(t);
  const b = page.request(B);
  const c = page.request(C);
  assert.equal(c(), true);
  assert.equal(b(), false, "B arrives after C");
});

test("an answer over text typed since asks first, and staying names the typed day", async (t) => {
  const page = await open(t);
  const b = page.request(B);
  page.type();
  assert.equal(b(), false);
  assert.equal(page.modal().classList.contains("hidden"), false);
  await page.choose("confirm-modal-cancel");
  assert.equal(page.asked.length, 0);
  assert.equal(page.notes.value, "typed");
  assert.equal(page.selected(), A);
  assert.equal(new URL(page.window.location.href).searchParams.get("day"), A);
});

test("leaving after the question asks for the day again and takes it", async (t) => {
  const page = await open(t);
  const b = page.request(B);
  page.type();
  b();
  await page.choose("confirm-modal-accept");
  assert.equal(page.asked.length, 1);
  assert.equal(page.asked[0][1], `/calendar/day/${B}`);
});

test("edits agreed to leave do not ask twice", async (t) => {
  const page = await open(t);
  page.type();
  page.window.document.querySelector(`button[data-day="${B}"]`).click();
  await page.choose("confirm-modal-accept");
  const b = page.request(B);
  assert.equal(b(), true);
});

test("a failed newest request leaves the grid on the day the panel shows", async (t) => {
  const page = await open(t);
  const b = page.click(B);
  b.send();
  b.fail();
  assert.equal(page.selected(), A);
});

test("a click htmx drops does not outrank the requests that go out", async (t) => {
  const page = await open(t);
  const first = page.click(B);
  first.send();
  const held = page.click(B);
  page.click(B); // dropped: nothing more is ever fired for it
  assert.equal(first.swap(), true);
  first.finish();
  held.send();
  assert.equal(held.swap(), true);
});

test("a held click sent late does not outrank a day clicked after it", async (t) => {
  const page = await open(t);
  const first = page.click(B);
  first.send();
  const held = page.click(B);
  const c = page.click(C);
  c.send();
  first.finish();
  held.send();
  assert.equal(c.swap(), true);
  assert.equal(held.swap(), false);
});

test("a declined delete does not cancel the open day request", async (t) => {
  const page = await open(t);
  const b = page.click(B);
  b.send();
  page.remove().finish(); // declined at the confirm: no before:request
  assert.equal(b.swap(), true);
});

// An answer that arrives after a newer save's, or after the calendar has replaced
// the form that asked, describes a day the page no longer shows. It must not change
// anything the next write relies on: the fingerprint of the day, the question an
// un-tick asks, the delete control's question and the kinds it names.

import test from "node:test";
import assert from "node:assert/strict";
import { readAppBundle, loadDOMWithScript, htmx4Detail } from "./_helpers.mjs";

const APP_BUNDLE = readAppBundle();
const TODAY = "2026-08-12";
const DAY_URL = `/api/v1/days/${TODAY}`;

const fields = (shown, note = "A") => `
  <input type="hidden" name="csrf_token" value="t">
  <input type="hidden" name="day_form_account" value="a">
  <input type="hidden" name="shown_day" value="${shown}">
  <input type="checkbox" name="is_period" value="true" data-period-toggle checked>
  <input type="number" name="bbt" value="36.5">
  <textarea name="notes" data-dashboard-notes>${note}</textarea>
  <div class="save-status" aria-live="polite"></div>`;

const formAttributes = `hx-put="${DAY_URL}" data-save-feedback data-day-conflict-refresh-url="/fresh"`;

const dashboard = (shown, note) => `<div data-dashboard-editor><form ${formAttributes}
    data-dashboard-save-form data-dashboard-date="${TODAY}" data-today-entry-exists="true">${fields(shown, note)}
    <div data-dashboard-autosave-indicator data-autosave-state="idle"></div></form></div>
  <button type="button" data-dashboard-clear-button data-dashboard-date="${TODAY}" hx-confirm="opened?"
    hx-vals='{"shown_day":"${shown}","delete_hidden":""}'>Clear today</button>`;

const editor = (shown) => `<form ${formAttributes} data-day-editor-form data-day-editor-date="${TODAY}">${fields(shown)}</form>
  <form data-day-delete-form data-day-delete-date="${TODAY}" hx-confirm="opened?">
    <input type="hidden" name="shown_day" value="${shown}"><input type="hidden" name="delete_hidden" value=""></form>`;

const html = (body) => `<!doctype html><html><head><meta name="csrf-token" content="t"></head><body>${body}</body></html>`;

const HEADERS = (name) => ({
  "X-Ovumcy-Day-Shown": `${name}.1.2.3`,
  "X-Ovumcy-Period-Off-Confirm": encodeURIComponent(`${name} un-tick?`),
  "X-Ovumcy-Period-Off-Confirm-Key": `${name}.key`,
  "X-Ovumcy-Delete-Confirm": encodeURIComponent(`${name} delete?`),
  "X-Ovumcy-Delete-Hidden": name,
});

async function settle() {
  for (let turn = 0; turn < 6; turn += 1) {
    await new Promise((resolve) => setTimeout(resolve, 0));
  }
}

async function load(body) {
  const calls = [];
  const dom = await loadDOMWithScript(APP_BUNDLE, {
    html: html(body),
    beforeRun: (window) => {
      window.fetch = (url, init = {}) =>
        new Promise((resolve) => {
          calls.push({
            method: init.method || "GET",
            body: new URLSearchParams(String(init.body || "")),
            async answer(headers, text = "", status = 200) {
              resolve({
                ok: status < 400,
                status,
                headers: { get: (name) => headers[name] ?? null },
                text: () => Promise.resolve(text),
              });
              await settle();
            },
          });
        });
    },
  });
  const { window } = dom;
  const { document } = window;
  return {
    dom,
    window,
    document,
    calls,
    form: document.querySelector("[data-dashboard-save-form], [data-day-editor-form]"),
    type(name, value) {
      const field = document.querySelector(`[name="${name}"]`);
      field.value = value;
      field.dispatchEvent(new window.Event("input", { bubbles: true }));
    },
    // A save through htmx (Enter in a journal field, the calendar's Save), held
    // on the wire until answered. htmx fires on the document once the form is gone.
    submit(form) {
      const sent = { elt: form, target: form, request: { method: "PUT", action: DAY_URL, body: new window.FormData(form) } };
      const { ctx } = htmx4Detail(sent);
      const fire = (name) =>
        (form.isConnected ? form : document).dispatchEvent(new window.CustomEvent(name, { bubbles: true, detail: { ctx } }));
      fire("htmx:config:request");
      ctx.request.body = new window.URLSearchParams(ctx.request.body);
      fire("htmx:before:request");
      return (headers) => {
        ctx.status = "response received";
        ctx.response = { status: 200, headers: { get: (name) => headers[name] ?? null } };
        ctx.text = "";
        fire("htmx:finally:request");
      };
    },
    state() {
      const control = document.querySelector("[data-dashboard-clear-button], [data-day-delete-form]");
      const input = (name) => control.querySelector(`[name="${name}"]`);
      const values = input("shown_day")
        ? { shown_day: input("shown_day").value, delete_hidden: input("delete_hidden").value }
        : JSON.parse(control.getAttribute("hx-vals"));
      const toggle = document.querySelector("[data-period-toggle]");
      return {
        shown: document.querySelector('form [name="shown_day"]').value,
        untick: toggle.getAttribute("data-period-off-confirm"),
        untickKey: toggle.getAttribute("data-period-off-confirm-key"),
        deletes: values.shown_day,
        hidden: values.delete_hidden,
        question: control.getAttribute("hx-confirm"),
      };
    },
  };
}

const says = (name) => ({
  shown: `${name}.1.2.3`,
  untick: `${name} un-tick?`,
  untickKey: `${name}.key`,
  deletes: `${name}.1.2.3`,
  hidden: name,
  question: `${name} delete?`,
});

test("an answered save changes what the page relies on", async () => {
  for (const body of [dashboard("opened"), editor("opened")]) {
    const page = await load(body);
    try {
      page.submit(page.form)(HEADERS("saved"));
      assert.deepEqual(page.state(), says("saved"));
    } finally {
      page.dom.window.close();
    }
  }
});

test("a save sent with Enter and answered after a newer autosave changes nothing", async () => {
  const page = await load(dashboard("opened"));
  try {
    page.type("bbt", "36.7");
    const answerFirst = page.submit(page.form);
    page.type("notes", "B");
    page.window.dispatchEvent(new page.window.Event("pagehide"));
    const newer = page.calls.find((call) => call.body.get("notes") === "B");
    await newer.answer(HEADERS("newer"));
    assert.deepEqual(page.state(), says("newer"));

    answerFirst(HEADERS("older"));
    assert.deepEqual(page.state(), says("newer"));
  } finally {
    page.dom.window.close();
  }
});

test("an autosave answered after a newer save sent with Enter changes nothing", async () => {
  const page = await load(dashboard("opened"));
  try {
    page.type("notes", "B");
    page.window.dispatchEvent(new page.window.Event("pagehide"));
    const [older] = page.calls;
    page.submit(page.form)(HEADERS("newer"));
    await older.answer(HEADERS("older"));
    assert.deepEqual(page.state(), says("newer"));
  } finally {
    page.dom.window.close();
  }
});

test("an answer to a day form the calendar has replaced leaves the new form alone", async () => {
  const page = await load(`<div id="day-editor">${editor("opened")}</div>`);
  try {
    const answerFirst = page.submit(page.form);
    page.document.querySelector("#day-editor").innerHTML = editor("reopened");
    const before = page.state();
    answerFirst(HEADERS("older"));
    assert.deepEqual(page.state(), before);
  } finally {
    page.dom.window.close();
  }
});

test("only the last press of a conflict choice is answered", async () => {
  const page = await load(dashboard("opened"));
  try {
    page.type("notes", "mine");
    page.window.__ovumcyResolveDaySaveConflict(page.form, "mine");
    page.window.__ovumcyResolveDaySaveConflict(page.form, "mine");
    const [first, second] = page.calls;
    await second.answer({}, html(dashboard("theirs", "stored")));
    await page.calls[2].answer(HEADERS("saved"));
    await first.answer({}, html(dashboard("theirs", "stored")));

    assert.equal(page.document.querySelector('[name="notes"]').value, "mine");
    assert.equal(page.state().shown, "saved.1.2.3");
  } finally {
    page.dom.window.close();
  }
});

test("a day read for a conflict choice before an own save was stored is read again", async () => {
  const page = await load(dashboard("opened"));
  try {
    page.type("notes", "mine");
    page.window.dispatchEvent(new page.window.Event("pagehide"));
    page.window.__ovumcyResolveDaySaveConflict(page.form, "mine");
    const [save, read] = page.calls;
    await save.answer(HEADERS("saved"));
    await read.answer({}, html(dashboard("before", "stored")));
    assert.equal(page.calls.length, 3, "the day is read again");
    assert.equal(page.calls[2].method, "GET");
    await page.calls[2].answer({}, html(dashboard("after", "mine")));

    assert.equal(page.document.querySelector('[name="notes"]').value, "mine");
    assert.equal(page.state().shown, "after");
  } finally {
    page.dom.window.close();
  }
});

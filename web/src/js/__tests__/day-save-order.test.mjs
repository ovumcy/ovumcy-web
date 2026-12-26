// Two saves of one closing page can reach the server in reverse order, so each
// day save carries an id (save_id) and names the saves of its day still
// unanswered (replaces_save). The server refuses a replaced save that arrives
// after the one naming it, and the page takes that refusal as superseded.

import test from "node:test";
import assert from "node:assert/strict";
import { readAppBundle, readHtmxSetup, loadDOMWithScript, htmx4Detail } from "./_helpers.mjs";

// The setup beside htmx decides where a DELETE keeps its fields.
const SCRIPTS = `${readHtmxSetup()}\n;${readAppBundle()}`;
const TODAY = "2026-08-12";
const DAY_URL = `/api/v1/days/${TODAY}`;
const HEX_ID = /^[0-9a-f]{32}$/;

const PAGE = `<!doctype html><html><head><meta name="csrf-token" content="t"></head><body>
  <div data-dashboard-editor><form hx-put="${DAY_URL}" hx-target="#save-status" data-save-feedback
    data-dashboard-save-form data-dashboard-date="${TODAY}" data-today-entry-exists="true"
    data-autosave-clear-url="${DAY_URL}?source=dashboard"
    data-day-save-failed-text="Couldn't save." data-day-save-retry-label="Try again">
    <input type="hidden" name="csrf_token" value="t">
    <input type="hidden" name="day_form_account" value="a">
    <textarea id="today-notes" name="notes" data-dashboard-notes>A</textarea>
    <div id="save-status" class="save-status" aria-live="polite"></div>
    <div data-dashboard-autosave-indicator data-autosave-state="idle"></div>
  </form></div>
  <button type="button" data-dashboard-clear-button data-dashboard-date="${TODAY}">Clear today</button>
</body></html>`;

const settle = () => new Promise((resolve) => setTimeout(resolve, 0));

const REPLACED = '<div class="status-error" data-flash-key="daylog.save_replaced">replaced</div>';

async function load() {
  const calls = [];
  const dom = await loadDOMWithScript(SCRIPTS, {
    html: PAGE,
    beforeRun: (window) => {
      window.htmx = { config: {} };
      window.fetch = (url, init) =>
        new Promise((resolve, reject) => {
          calls.push({
            fail: () => reject(new TypeError("network")),
            url: String(url),
            init,
            body: new URLSearchParams(String(init.body || "")),
            answer(status = 200, text = "") {
              resolve({
                ok: status < 400,
                status,
                headers: { get: () => null },
                text: () => Promise.resolve(text),
              });
              return settle();
            },
          });
        });
    },
  });
  const { window } = dom;
  const form = window.document.querySelector("[data-dashboard-save-form]");
  return {
    dom,
    window,
    calls,
    form,
    type(value) {
      const notes = window.document.querySelector("#today-notes");
      notes.value = value;
      notes.dispatchEvent(new window.Event("input", { bubbles: true }));
    },
    async leave() {
      window.dispatchEvent(new window.Event("pagehide"));
      await settle();
    },
    // One htmx request, up to the point where it goes on the wire.
    htmxSend(elt, method, action, body) {
      const detail = htmx4Detail({ elt, request: { method, action, body } });
      const fire = (name) => elt.dispatchEvent(new window.CustomEvent(name, { bubbles: true, detail }));
      fire("htmx:config:request");
      // htmx moves a DELETE's fields into the URL and drops the body; any other
      // body becomes a URLSearchParams.
      detail.ctx.request.body = method === "DELETE" ? null : new window.URLSearchParams(detail.ctx.request.body);
      fire("htmx:before:request");
      return { detail, fire };
    },
  };
}

test("the closing request names the save still open", async () => {
  const page = await load();
  try {
    page.type("B");
    await page.leave();
    page.type("A");
    await page.leave();

    assert.equal(page.calls.length, 2);
    const [open, closing] = page.calls;
    assert.match(open.body.get("save_id"), HEX_ID);
    assert.deepEqual(open.body.getAll("replaces_save"), []);
    assert.match(closing.body.get("save_id"), HEX_ID);
    assert.notEqual(closing.body.get("save_id"), open.body.get("save_id"));
    assert.deepEqual(closing.body.getAll("replaces_save"), [open.body.get("save_id")]);
  } finally {
    page.dom.window.close();
  }
});

test("an answered save is not named", async () => {
  const page = await load();
  try {
    page.type("B");
    await page.leave();
    await page.calls[0].answer(200);
    page.type("C");
    await page.leave();

    assert.equal(page.calls.length, 2);
    assert.deepEqual(page.calls[1].body.getAll("replaces_save"), []);
  } finally {
    page.dom.window.close();
  }
});

test("an htmx save and the closing request name what is still open", async () => {
  const page = await load();
  try {
    page.type("B");
    await page.leave();
    const autosaveID = page.calls[0].body.get("save_id");

    page.type("C");
    const { detail } = page.htmxSend(page.form, "PUT", DAY_URL, new page.window.FormData(page.form));
    const sent = new URLSearchParams(detail.ctx.request.body);
    assert.match(sent.get("save_id"), HEX_ID);
    assert.deepEqual(sent.getAll("replaces_save"), [autosaveID]);

    page.type("A");
    await page.leave();
    assert.deepEqual(page.calls[1].body.getAll("replaces_save"), [autosaveID, sent.get("save_id")]);
  } finally {
    page.dom.window.close();
  }
});

test("an answered htmx save is not named", async () => {
  const page = await load();
  try {
    page.type("B");
    const request = page.htmxSend(page.form, "PUT", DAY_URL, new page.window.FormData(page.form));
    request.detail.ctx.response = { status: 200, headers: { get: () => null } };
    request.detail.ctx.text = "";
    request.fire("htmx:finally:request");
    page.type("C");
    await page.leave();

    assert.deepEqual(page.calls[0].body.getAll("replaces_save"), []);
  } finally {
    page.dom.window.close();
  }
});

test("Clear today names the save still open", async () => {
  const page = await load();
  try {
    page.type("B");
    await page.leave();
    const button = page.window.document.querySelector("[data-dashboard-clear-button]");
    const { detail } = page.htmxSend(button, "DELETE", `${DAY_URL}?source=dashboard`, new page.window.FormData());

    assert.deepEqual(detail.ctx.request.body.getAll("replaces_save"), [page.calls[0].body.get("save_id")]);
    assert.match(detail.ctx.request.body.get("save_id"), HEX_ID);
  } finally {
    page.dom.window.close();
  }
});

// The calendar re-renders a day's form while its save is open. The new form's
// save carries only its own change, so it may not replace the open one.
test("a save names no save of another form of the same day", async () => {
  const page = await load();
  try {
    page.type("B");
    await page.leave();
    const editor = page.window.document.createElement("div");
    editor.innerHTML = `<form hx-put="${DAY_URL}" data-day-editor-form data-day-editor-date="${TODAY}">
      <input type="hidden" name="mood" value="4"></form>`;
    page.window.document.body.appendChild(editor);
    const form = editor.firstChild;
    const { detail } = page.htmxSend(form, "PUT", DAY_URL, new page.window.FormData(form));
    const sent = new URLSearchParams(detail.ctx.request.body);

    assert.match(sent.get("save_id"), HEX_ID);
    assert.deepEqual(sent.getAll("replaces_save"), []);
  } finally {
    page.dom.window.close();
  }
});

// The delete may land first: the server then takes the emptied day as this
// page's own doing, not as a change made elsewhere.
test("a save names the delete of its day still open", async () => {
  const page = await load();
  try {
    const button = page.window.document.querySelector("[data-dashboard-clear-button]");
    const { detail } = page.htmxSend(button, "DELETE", `${DAY_URL}?source=dashboard`, new page.window.FormData());
    page.type("C");
    await page.leave();

    assert.deepEqual(page.calls[0].body.getAll("replaces_save"), [detail.ctx.request.body.get("save_id")]);
    assert.equal(page.calls[0].body.get("base_notes"), "A");
  } finally {
    page.dom.window.close();
  }
});

// A save whose answer was lost may have landed. What it wrote is named by the
// next save even when it was put back since, and no longer once that one is
// accepted.
test("a save without an answer is taken back by the next one", async () => {
  const page = await load();
  const lose = (call) => {
    call.fail();
    return settle();
  };
  try {
    page.type("B");
    await page.leave();
    await lose(page.calls[0]);
    page.type("A");
    await page.leave();
    const second = page.calls[1];
    assert.equal(second.body.get("notes"), "A");
    assert.equal(second.body.get("base_notes"), "A");
    assert.deepEqual(second.body.getAll("replaces_save"), [page.calls[0].body.get("save_id")]);

    await second.answer(200);
    page.type("C");
    await page.leave();
    assert.deepEqual(page.calls[2].body.getAll("replaces_save"), []);
  } finally {
    page.dom.window.close();
  }
});

// The server takes four names. The fields of an older save are still named,
// with their base: if that one landed, the closing save is refused.
test("a fifth open save leaves the oldest unnamed, never its field unchecked", async () => {
  const page = await load();
  try {
    for (const value of ["B", "C", "D", "E", "F"]) {
      page.type(value);
      page.htmxSend(page.form, "PUT", DAY_URL, new page.window.FormData(page.form));
      page.form.__ovumcyDayPatchSentEntries = null;
    }
    page.type("A");
    await page.leave();
    const { body } = page.calls[0];
    assert.equal(body.getAll("replaces_save").length, 4);
    assert.equal(body.get("notes"), "A");
    assert.equal(body.get("base_notes"), "A");
  } finally {
    page.dom.window.close();
  }
});

test("the undo that deletes the day names a save still open", async () => {
  const page = await load();
  try {
    page.type("B");
    const { detail } = page.htmxSend(page.form, "PUT", DAY_URL, new page.window.FormData(page.form));
    const openID = new URLSearchParams(detail.ctx.request.body).get("save_id");
    page.form.__ovumcyAutosaveUndo = { entries: [], empty: true };
    page.form.__ovumcyAutosaveUndoAfter = [];
    const undo = page.window.document.createElement("button");
    undo.setAttribute("data-dashboard-autosave-undo", "");
    page.form.appendChild(undo);
    undo.click();
    await settle();

    const deleted = page.calls.find((call) => call.init.method === "DELETE");
    assert.ok(deleted, "the undo deletes the day");
    assert.deepEqual(deleted.body.getAll("replaces_save"), [openID]);
  } finally {
    page.dom.window.close();
  }
});

test("a save refused as replaced is not reported as a failure", async () => {
  const page = await load();
  try {
    page.type("B");
    await page.leave();
    page.type("A");
    await page.leave();
    await page.calls[1].answer(200);
    await page.calls[0].answer(409, REPLACED);

    assert.equal(page.form.querySelector("[data-day-save-failed]"), null);
    assert.ok(!page.form.__ovumcySaveRefused);
    assert.ok(!page.form.__ovumcyAutosaveFailed);
    assert.equal(page.form.dataset.autosaveDirty, "true", "the newer value is still owed");
  } finally {
    page.dom.window.close();
  }
});

test("an htmx save refused as replaced is not reported as a failure", async () => {
  const page = await load();
  try {
    page.type("B");
    const request = page.htmxSend(page.form, "PUT", DAY_URL, new page.window.FormData(page.form));
    request.detail.ctx.response = { status: 409, headers: { get: () => null } };
    request.detail.ctx.text = REPLACED;
    request.fire("htmx:before:swap");
    request.fire("htmx:response:error");
    request.fire("htmx:finally:request");

    assert.equal(page.form.querySelector("[data-day-save-failed]"), null);
    assert.equal(page.form.querySelector(".status-error"), null);
    assert.ok(!page.form.__ovumcySaveRefused);
  } finally {
    page.dom.window.close();
  }
});

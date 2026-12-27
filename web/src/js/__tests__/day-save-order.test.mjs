// The saves of one page can reach the server in any order, so each day write says
// its place among them (save_order): the page, the form, a rising number, and the
// oldest write it replaces that is still unanswered. The server refuses a write
// arriving after a later one, and the page takes that refusal as superseded.

import test from "node:test";
import assert from "node:assert/strict";
import { readAppBundle, readHtmxSetup, loadDOMWithScript, htmx4Detail } from "./_helpers.mjs";

// The setup beside htmx decides where a DELETE keeps its fields.
const SCRIPTS = `${readHtmxSetup()}\n;${readAppBundle()}`;
const TODAY = "2026-08-12";
const DAY_URL = `/api/v1/days/${TODAY}`;

// save_order is page.form.number.open; form is 0 for a delete, and open is the
// write's own number when it replaces no unanswered one.
function orderOf(body) {
  const sent = body.getAll("save_order");
  assert.equal(sent.length, 1, "one save_order");
  const [, page, form, number, open] = /^([0-9a-f]{32})\.(\d+)\.(\d+)\.(\d+)$/.exec(sent[0]) || assert.fail(sent[0]);
  return { page, form: Number(form), number: Number(number), open: Number(open) };
}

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

const CALENDAR_PAGE = `<!doctype html><html><head><meta name="csrf-token" content="t"></head><body>
  <form hx-put="${DAY_URL}" hx-target="#save-status" data-save-feedback data-day-editor-form data-day-editor-date="${TODAY}">
    <input type="hidden" name="csrf_token" value="t">
    <input type="hidden" name="day_form_account" value="a">
    <textarea id="today-notes" name="notes">A</textarea>
    <div id="save-status" class="save-status" aria-live="polite"></div>
  </form></body></html>`;

const settle = () => new Promise((resolve) => setTimeout(resolve, 0));

const REPLACED = '<div class="status-error" data-flash-key="daylog.save_replaced">replaced</div>';

async function load(html = PAGE) {
  const calls = [];
  const dom = await loadDOMWithScript(SCRIPTS, {
    html,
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
  const form = window.document.querySelector("form");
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

test("the closing request comes after the save still open", async () => {
  const page = await load();
  try {
    page.type("B");
    await page.leave();
    page.type("A");
    await page.leave();

    assert.equal(page.calls.length, 2);
    const [open, closing] = page.calls;
    const { page: id } = orderOf(open.body);
    assert.deepEqual(orderOf(open.body), { page: id, form: 1, number: 1, open: 1 });
    assert.deepEqual(orderOf(closing.body), { page: id, form: 1, number: 2, open: 1 });
  } finally {
    page.dom.window.close();
  }
});

test("a page that comes back takes the save it left with as its base", async () => {
  const page = await load();
  try {
    page.type("B");
    await page.leave();
    page.type("C");
    await page.leave();
    await page.calls[0].answer(200);
    await page.calls[1].answer(200);
    page.type("B");
    await page.leave();

    const { body } = page.calls[2];
    assert.equal(body.get("notes"), "B");
    assert.equal(body.get("base_notes"), "C");
  } finally {
    page.dom.window.close();
  }
});

// The page sends an open Save again as it goes. When the first copy was stored,
// the second is refused as replaced, and that says nothing about the first.
test("a save stored before its second copy was refused is still replaced", async () => {
  const page = await load(CALENDAR_PAGE);
  try {
    page.type("B");
    page.htmxSend(page.form, "PUT", DAY_URL, new page.window.FormData(page.form));
    await page.leave();
    assert.equal(page.calls.length, 1);
    const { number } = orderOf(page.calls[0].body);
    await page.calls[0].answer(409, REPLACED);

    page.type("A");
    const { detail } = page.htmxSend(page.form, "PUT", DAY_URL, new page.window.FormData(page.form));
    const { body } = detail.ctx.request;
    assert.equal(orderOf(body).open, number);
    assert.equal(body.get("notes"), "A");
  } finally {
    page.dom.window.close();
  }
});

test("a save refused as replaced by its own second copy is still replaced", async () => {
  const page = await load(CALENDAR_PAGE);
  try {
    page.type("B");
    const { detail: open, fire } = page.htmxSend(page.form, "PUT", DAY_URL, new page.window.FormData(page.form));
    await page.leave();
    const { number } = orderOf(page.calls[0].body);
    page.calls[0].fail();
    await settle();
    open.ctx.response = { status: 409, headers: { get: () => null } };
    open.ctx.text = REPLACED;
    fire("htmx:finally:request");

    page.type("A");
    const { detail } = page.htmxSend(page.form, "PUT", DAY_URL, new page.window.FormData(page.form));
    assert.equal(orderOf(detail.ctx.request.body).open, number);
    assert.equal(detail.ctx.request.body.get("notes"), "A");
  } finally {
    page.dom.window.close();
  }
});

test("an answered save is not counted as open", async () => {
  const page = await load();
  try {
    page.type("B");
    await page.leave();
    await page.calls[0].answer(200);
    page.type("C");
    await page.leave();

    assert.equal(page.calls.length, 2);
    assert.equal(orderOf(page.calls[1].body).open, 2);
  } finally {
    page.dom.window.close();
  }
});

test("an htmx save and the closing request count what is still open", async () => {
  const page = await load();
  try {
    page.type("B");
    await page.leave();
    page.type("C");
    const { detail } = page.htmxSend(page.form, "PUT", DAY_URL, new page.window.FormData(page.form));
    const sent = new URLSearchParams(detail.ctx.request.body);
    const { page: id } = orderOf(page.calls[0].body);
    assert.deepEqual(orderOf(sent), { page: id, form: 1, number: 2, open: 1 });

    page.type("A");
    await page.leave();
    assert.deepEqual(orderOf(page.calls[1].body), { page: id, form: 1, number: 3, open: 1 });
  } finally {
    page.dom.window.close();
  }
});

test("an answered htmx save is not counted as open", async () => {
  const page = await load();
  try {
    page.type("B");
    const request = page.htmxSend(page.form, "PUT", DAY_URL, new page.window.FormData(page.form));
    request.detail.ctx.response = { status: 200, headers: { get: () => null } };
    request.detail.ctx.text = "";
    request.fire("htmx:finally:request");
    page.type("C");
    await page.leave();

    assert.equal(orderOf(page.calls[0].body).open, 2);
  } finally {
    page.dom.window.close();
  }
});

test("Clear today comes after the save still open", async () => {
  const page = await load();
  try {
    page.type("B");
    await page.leave();
    const button = page.window.document.querySelector("[data-dashboard-clear-button]");
    const { detail } = page.htmxSend(button, "DELETE", `${DAY_URL}?source=dashboard`, new page.window.FormData());

    const { page: id } = orderOf(page.calls[0].body);
    assert.deepEqual(orderOf(detail.ctx.request.body), { page: id, form: 0, number: 2, open: 1 });
  } finally {
    page.dom.window.close();
  }
});

// The calendar re-renders a day's form while its save is open. The new form's
// save carries only its own change, so it may not replace the open one.
test("a save does not come after one of another form of the same day", async () => {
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

    const { page: id } = orderOf(page.calls[0].body);
    assert.deepEqual(orderOf(sent), { page: id, form: 2, number: 2, open: 2 });
  } finally {
    page.dom.window.close();
  }
});

// The delete may land first: the server then takes the emptied day as this
// page's own doing, not as a change made elsewhere.
test("a save comes after the delete of its day still open", async () => {
  const page = await load();
  try {
    const button = page.window.document.querySelector("[data-dashboard-clear-button]");
    const { detail } = page.htmxSend(button, "DELETE", `${DAY_URL}?source=dashboard`, new page.window.FormData());
    page.type("C");
    await page.leave();

    assert.equal(orderOf(detail.ctx.request.body).number, 1);
    assert.equal(orderOf(page.calls[0].body).open, 1);
    assert.equal(page.calls[0].body.get("base_notes"), "A");
  } finally {
    page.dom.window.close();
  }
});

// A save whose answer was lost may have landed. The next save states what it
// wrote even when it was put back since, and no longer once that one is accepted.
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
    assert.equal(orderOf(second.body).open, 1);

    await second.answer(200);
    page.type("C");
    await page.leave();
    assert.equal(orderOf(page.calls[2].body).open, 3);
  } finally {
    page.dom.window.close();
  }
});

// The order has no limit: with any number of answers lost, the next save still
// comes after the very first one and states the field it wrote.
test("a save comes after every one whose answer was lost", async () => {
  const page = await load();
  try {
    for (let count = 1; count <= 12; count++) {
      page.type(`text ${count}`);
      await page.leave();
      assert.equal(page.calls.length, count);
      page.calls[count - 1].fail();
      await settle();
    }
    page.type("A");
    await page.leave();
    const { body } = page.calls[12];
    assert.deepEqual({ ...orderOf(body), page: "" }, { page: "", form: 1, number: 13, open: 1 });
    assert.equal(body.get("notes"), "A");
    assert.equal(body.get("base_notes"), "A");
  } finally {
    page.dom.window.close();
  }
});

// htmx holds a save pressed while another is open and sends it when that one is
// answered, with the text of when it was pressed. Newer text may have been saved
// in between.
test("text saved while an older save was held is sent again", async () => {
  const page = await load();
  try {
    const form = () => new page.window.FormData(page.form);
    page.type("B");
    const first = page.htmxSend(page.form, "PUT", DAY_URL, form());
    page.type("C");
    const held = htmx4Detail({ elt: page.form, request: { method: "PUT", action: DAY_URL, body: form() } });
    const fireHeld = (name) => page.form.dispatchEvent(new page.window.CustomEvent(name, { bubbles: true, detail: held }));
    fireHeld("htmx:config:request");
    held.ctx.request.body = new page.window.URLSearchParams(held.ctx.request.body);
    page.type("D");
    await page.leave();
    await page.calls[0].answer(200);
    const answer = (detail, fire) => {
      detail.ctx.response = { status: 200, headers: { get: () => null } };
      detail.ctx.text = "";
      fire("htmx:finally:request");
    };
    answer(first.detail, first.fire);
    fireHeld("htmx:before:request");
    assert.equal(held.ctx.request.body.get("notes"), "C");
    answer(held, fireHeld);

    assert.equal(page.window.document.querySelector("#today-notes").value, "D");
    assert.equal(page.form.dataset.autosaveDirty, "true", "the server holds C, the page shows D");
    await page.leave();
    assert.equal(page.calls[1].body.get("notes"), "D");
    assert.equal(page.calls[1].body.get("base_notes"), "C");
  } finally {
    page.dom.window.close();
  }
});

test("the undo that deletes the day comes after a save still open", async () => {
  const page = await load();
  try {
    page.type("B");
    const { detail } = page.htmxSend(page.form, "PUT", DAY_URL, new page.window.FormData(page.form));
    const { page: id } = orderOf(new URLSearchParams(detail.ctx.request.body));
    page.form.__ovumcyAutosaveUndo = { entries: [], empty: true };
    page.form.__ovumcyAutosaveUndoAfter = [];
    const undo = page.window.document.createElement("button");
    undo.setAttribute("data-dashboard-autosave-undo", "");
    page.form.appendChild(undo);
    undo.click();
    await settle();

    const deleted = page.calls.find((call) => call.init.method === "DELETE");
    assert.ok(deleted, "the undo deletes the day");
    assert.deepEqual(orderOf(deleted.body), { page: id, form: 0, number: 2, open: 1 });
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

// A success counts only when Ovumcy itself answered. A proxy's sign-in or
// maintenance page can arrive from the same address with status 200: nothing was
// saved, exported or restored then, and the page must not say so.

import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { readAppBundle, readSettingsExportBundle, loadDOMWithScript, htmx4Detail } from "./_helpers.mjs";

const IMPORT_BUNDLE = readFileSync(new URL("../../../static/js/settings-import.js", import.meta.url), "utf8");
const settle = (ms = 0) => new Promise((resolve) => setTimeout(resolve, ms));

// A sign-in page of something in front of Ovumcy, from Ovumcy's own address.
const foreignPage = () => ({
  foreign: true,
  ok: true,
  status: 200,
  headers: { get: (name) => (name === "Content-Type" ? "text/html" : null) },
  text: () => Promise.resolve("<!doctype html><title>Sign in</title>"),
  json: () => Promise.reject(new SyntaxError("not JSON")),
  blob: () => Promise.resolve({}),
});

const DASHBOARD = `<!doctype html><html><head><meta name="csrf-token" content="t"></head><body>
  <div data-dashboard-editor>
    <form hx-put="/api/v1/days/2026-08-12" hx-target="#save-status" data-save-feedback
      data-dashboard-save-form data-dashboard-date="2026-08-12" data-today-entry-exists="false"
      data-autosave-clear-url="/api/v1/days/2026-08-12?source=dashboard"
      data-autosave-saved="Saved" data-autosave-undo="Undo"
      data-day-save-failed-text="Couldn't save" data-day-save-retry-label="Try again">
      <input type="hidden" name="csrf_token" value="t">
      <textarea name="notes" data-dashboard-notes></textarea>
      <div id="save-status" class="save-status"></div>
      <div data-dashboard-autosave-indicator data-autosave-state="idle"></div>
    </form>
  </div></body></html>`;

async function dashboard() {
  const calls = [];
  const server = { foreign: false };
  const dom = await loadDOMWithScript(readAppBundle(), {
    html: DASHBOARD,
    beforeRun: (window) => {
      window.fetch = (url, init) => {
        calls.push({ url: String(url), method: init.method, body: String(init.body || "") });
        return Promise.resolve(
          server.foreign ? foreignPage() : { ok: true, status: 200, headers: { get: () => null }, text: async () => "" }
        );
      };
    },
  });
  const { document } = dom.window;
  const form = document.querySelector("form");
  return {
    dom,
    form,
    calls,
    server,
    state: () => document.querySelector("[data-dashboard-autosave-indicator]").dataset.autosaveState,
    type(text) {
      const notes = document.querySelector("textarea");
      notes.value = text;
      notes.dispatchEvent(new dom.window.Event("input", { bubbles: true }));
    },
  };
}

test("a save answered by a page that is not Ovumcy's is not called saved and is sent again", async () => {
  const { dom, form, calls, server, state, type } = await dashboard();
  server.foreign = true;
  type("typed");
  await settle(2100);

  assert.equal(calls.filter((call) => call.method === "PATCH").length, 1);
  assert.notEqual(state(), "saved");
  assert.equal(form.dataset.autosaveDirty, "true", "the edit is still owed");
  const retry = dom.window.document.querySelector("[data-day-save-failed] button");
  assert.ok(retry, "the owner is told and offered another try");

  server.foreign = false;
  retry.click();
  await settle(20);
  const resent = calls.filter((call) => call.method === "PATCH");
  assert.equal(resent.length, 2);
  assert.equal(new URLSearchParams(resent[1].body).get("notes"), "typed");
  assert.equal(state(), "saved");
  dom.window.close();
});

test("an undo answered by a page that is not Ovumcy's puts the step back", async () => {
  const { dom, calls, server, state, type } = await dashboard();
  type("typed");
  await settle(2100);
  assert.equal(state(), "saved");

  server.foreign = true;
  dom.window.document.querySelector("[data-dashboard-autosave-undo]").click();
  await settle(20);
  assert.equal(calls.at(-1).method, "DELETE");
  assert.notEqual(state(), "saved");
  assert.equal(dom.window.document.querySelector("textarea").value, "typed");
  dom.window.close();
});

test("an htmx write takes an answer that is not Ovumcy's for no answer", async () => {
  const dom = await loadDOMWithScript(readAppBundle(), { html: DASHBOARD });
  const { window } = dom;
  const ctxFor = (method) => {
    const detail = htmx4Detail({ elt: window.document.querySelector("form"), request: { method } });
    window.document.dispatchEvent(new window.CustomEvent("htmx:config:request", { detail }));
    return detail.ctx;
  };
  const send = (ctx, answer) => {
    window.fetch = async () => answer;
    return (ctx.fetch || window.fetch)("/api/v1/x", ctx.request);
  };

  for (const method of ["PUT", "POST", "PATCH", "DELETE"]) {
    await assert.rejects(send(ctxFor(method), foreignPage()), method);
    const own = { ok: true, status: 200, headers: { get: () => null } };
    assert.equal(await send(ctxFor(method), own), own);
  }
  const refusal = { ...foreignPage(), ok: false, status: 502 };
  assert.equal(await send(ctxFor("PUT"), refusal), refusal, "a refusal keeps its own notice");
  const page = foreignPage();
  assert.equal(await send(ctxFor("GET"), page), page, "a page that is only read stores nothing");
  dom.window.close();
});

test("an export answered by a page that is not Ovumcy's is not handed over as a file", async () => {
  const toasts = [];
  let downloads = 0;
  const dom = await loadDOMWithScript(readSettingsExportBundle(), {
    html: `<!doctype html><html><head></head><body><section data-export-section
        data-export-min="2026-01-10" data-export-max="2026-05-05" data-export-failed="Export failed.">
      <input id="export-from" type="text" value="2026-01-10"><input id="export-to" type="text" value="2026-05-05">
      <button type="button" data-export-action data-export-type="json" data-export-endpoint="/api/v1/exports/json">JSON</button>
      <p data-export-summary-total></p><p data-export-summary-range></p></section></body></html>`,
    beforeRun(window) {
      window.showToast = (message, kind) => toasts.push([message, kind]);
      window.URL.createObjectURL = () => "blob:x";
      window.URL.revokeObjectURL = () => {};
      window.HTMLAnchorElement.prototype.click = () => (downloads += 1);
      window.fetch = async () => foreignPage();
    },
  });
  dom.window.document.querySelector("[data-export-action]").click();
  await settle(50);
  assert.equal(downloads, 0);
  assert.deepEqual(toasts, [["Export failed.", "error"]]);
  dom.window.close();
});

test("a restore answered by a page that is not Ovumcy's is not called restored", async () => {
  const toasts = [];
  let restored = 0;
  const dom = await loadDOMWithScript(IMPORT_BUNDLE, {
    html: `<!doctype html><html><head></head><body>
      <details open data-import-section data-import-csrf="t" data-import-failed="Restore failed.">
        <form data-import-form><input type="file" data-import-file><button type="submit" data-import-submit>Restore</button></form>
      </details></body></html>`,
    beforeRun(window) {
      window.showToast = (message, kind) => toasts.push([message, kind]);
      window.fetch = async () => foreignPage();
    },
  });
  const { window } = dom;
  window.document.addEventListener("ovumcy:days-restored", () => (restored += 1));
  Object.defineProperty(window.document.querySelector("[data-import-file]"), "files", {
    value: [new window.File(['{"entries":[]}'], "export.json", { type: "application/json" })],
  });
  window.document
    .querySelector("[data-import-form]")
    .dispatchEvent(new window.Event("submit", { bubbles: true, cancelable: true }));
  for (let attempt = 0; attempt < 50 && toasts.length === 0; attempt += 1) {
    await settle(10);
  }
  assert.deepEqual(toasts, [["Restore failed.", "error"]]);
  assert.equal(restored, 0);
  dom.window.close();
});

test("leaving the dashboard asks while an edit has not been sent", async () => {
  const { dom, calls, type } = await dashboard();
  const leave = () => {
    const event = new dom.window.Event("beforeunload", { cancelable: true });
    dom.window.dispatchEvent(event);
    return event.defaultPrevented;
  };
  assert.equal(leave(), false, "nothing was typed");

  type("typed");
  assert.equal(leave(), true, "the edit waits for its save");
  assert.equal(calls.length, 0, "the question itself sends nothing");

  type("");
  assert.equal(leave(), false, "an edit taken back is none");

  type("typed again");
  await settle(2100);
  assert.equal(leave(), false, "the edit is saved");
  dom.window.close();
});

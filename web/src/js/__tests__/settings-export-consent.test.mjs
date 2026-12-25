// What the export card asks the server for, and for whom.

import test from "node:test";
import assert from "node:assert/strict";
import { readSettingsExportBundle, loadDOMWithScript } from "./_helpers.mjs";

const SETTINGS_EXPORT_BUNDLE = readSettingsExportBundle();

function page({ empty = false, last = "2026-05-05" } = {}) {
  const bounds = empty ? "" : `data-export-min="2026-01-10" data-export-max="${last}"`;
  const from = empty ? "" : "2026-01-10";
  const to = empty ? "" : "2026-05-05";
  return `<!doctype html><html lang="en"><head></head><body data-account-binding="binding-of-a">
  <section data-export-section ${bounds}
    data-export-account-changed="Another account is signed in."
    data-export-failed="Export failed."
    data-export-summary-total-template="Total: %d">
    <input id="export-from" type="text" value="${from}">
    <input id="export-to" type="text" value="${to}">
    <button type="button" data-export-preset="all">All</button>
    <button type="button" data-export-preset="30">30</button>
    <button type="button" data-export-action data-export-endpoint="/api/v1/exports/csv">CSV</button>
    <p data-export-summary-total></p>
    <p data-export-summary-range></p>
  </section>
</body></html>`;
}

const settle = () => new Promise((resolve) => setTimeout(resolve, 250));

async function load({ empty = false, last, status = 200 } = {}) {
  const requests = [];
  const toasts = [];
  let total = 1;
  const dom = await loadDOMWithScript(SETTINGS_EXPORT_BUNDLE, {
    html: page({ empty, last }),
    beforeRun(window) {
      window.showToast = (message, kind) => toasts.push([message, kind]);
      window.URL.createObjectURL = () => "blob:x";
      window.URL.revokeObjectURL = () => {};
      window.HTMLAnchorElement.prototype.click = () => {};
      window.fetch = async (url, options) => {
        requests.push({ url, headers: options.headers });
        return {
          ok: status === 200,
          status,
          headers: { get: () => "" },
          blob: async () => new window.Blob(["x"]),
          json: async () => ({ total_entries: total, has_data: false }),
        };
      };
    },
  });
  await settle();
  const doc = dom.window.document;
  return {
    dom,
    doc,
    requests,
    toasts,
    setTotal(value) {
      total = value;
    },
    async download() {
      requests.length = 0;
      doc.querySelector("[data-export-action]").click();
      await settle();
      return requests.map((request) => request.url);
    },
    async preset(name) {
      doc.querySelector(`[data-export-preset="${name}"]`).click();
      await settle();
    },
  };
}

const downloadsOf = (urls) => urls.filter((url) => url.startsWith("/api/v1/exports/csv"));

test("an untouched range and All time send neither from nor to", async () => {
  const view = await load();
  assert.deepEqual(view.requests.map((request) => request.url), ["/api/v1/exports/summary"]);
  assert.deepEqual(downloadsOf(await view.download()), ["/api/v1/exports/csv"]);

  await view.preset("30");
  assert.match(downloadsOf(await view.download())[0], /\?from=2026-\d\d-\d\d&to=2026-\d\d-\d\d$/);

  await view.preset("all");
  assert.deepEqual(downloadsOf(await view.download()), ["/api/v1/exports/csv"]);
  view.dom.window.close();
});

test("an untouched range that ends before the last stored day asks for everything", async () => {
  const view = await load({ last: "2026-05-07" });
  assert.deepEqual(downloadsOf(await view.download()), ["/api/v1/exports/csv"]);
  view.dom.window.close();
});

test("a typed date is sent, a blur that changes nothing is not a choice", async () => {
  const view = await load();
  const from = view.doc.querySelector("#export-from");
  from.dispatchEvent(new view.dom.window.Event("blur"));
  assert.deepEqual(downloadsOf(await view.download()), ["/api/v1/exports/csv"]);

  from.value = "2026-02-01";
  from.dispatchEvent(new view.dom.window.Event("input"));
  assert.deepEqual(downloadsOf(await view.download()), ["/api/v1/exports/csv?from=2026-02-01&to=2026-05-05"]);
  view.dom.window.close();
});

test("the summary is read again after a download and after a restore", async () => {
  const view = await load();
  const total = view.doc.querySelector("[data-export-summary-total]");

  view.setTotal(2);
  assert.ok((await view.download()).includes("/api/v1/exports/summary"));
  assert.equal(total.textContent, "Total: 2");

  view.setTotal(3);
  view.doc.dispatchEvent(new view.dom.window.CustomEvent("ovumcy:days-restored"));
  await settle();
  assert.equal(total.textContent, "Total: 3");
  view.dom.window.close();
});

test("an account with no days at page load exports what was added since", async () => {
  const view = await load({ empty: true });
  assert.deepEqual(downloadsOf(await view.download()), ["/api/v1/exports/csv"]);

  view.setTotal(4);
  view.doc.dispatchEvent(new view.dom.window.CustomEvent("ovumcy:days-restored"));
  await settle();
  assert.equal(view.doc.querySelector("[data-export-summary-total]").textContent, "Total: 4");
  view.dom.window.close();
});

test("the summary and the download name the account of the page", async () => {
  const view = await load();
  const summary = view.requests[0];
  await view.download();
  for (const request of [summary, ...view.requests]) {
    assert.equal(request.headers["X-Ovumcy-Day-Form-Account"], "binding-of-a", request.url);
  }
  view.dom.window.close();
});

test("a refusal for another account says so and saves no file", async () => {
  const view = await load({ status: 409 });
  assert.deepEqual(view.toasts, [["Another account is signed in.", "error"]]);
  view.toasts.length = 0;
  await view.download();
  assert.deepEqual(view.toasts, [["Another account is signed in.", "error"]]);
  view.dom.window.close();
});

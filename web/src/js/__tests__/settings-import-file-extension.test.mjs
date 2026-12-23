// Covers the file-name check of the settings restore client
// (web/src/js/settings-import/00-restore.js, bundled into
// web/static/js/settings-import.js). The server receives the file's text and
// never its name, so the extension is judged here (ASVS V5.2.2): a file whose
// name does not end in .json is refused before it is read or sent, and an export
// under the name this app gives it always goes through.

import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import path from "node:path";
import { loadDOMWithScript } from "./_helpers.mjs";

const here = path.dirname(fileURLToPath(import.meta.url));
const IMPORT_BUNDLE = readFileSync(
  path.resolve(here, "..", "..", "..", "static", "js", "settings-import.js"),
  "utf8"
);

const WRONG_EXTENSION = "COPY-wrong-extension";
const RESTORED = "COPY-restored %d %d %d";
const EXPORT_TEXT = '{"entries":[]}';

async function restoreNamed(name) {
  const toasts = [];
  const sent = [];
  const dom = await loadDOMWithScript(IMPORT_BUNDLE, {
    html: `<!doctype html><html><head></head><body>
      <details open data-import-section data-import-csrf="csrf-abc" data-import-account="binding"
        data-import-wrong-extension="${WRONG_EXTENSION}" data-import-success-template="${RESTORED}">
        <form data-import-form>
          <input type="file" data-import-file>
          <button type="submit" data-import-submit>Restore</button>
        </form>
      </details>
    </body></html>`,
    beforeRun(window) {
      window.showToast = function (message, kind) {
        toasts.push({ message, kind });
      };
      window.fetch = function (_url, options) {
        sent.push(options.body);
        return Promise.resolve({
          ok: true,
          status: 200,
          json: () => Promise.resolve({ ok: true, added: 0, skipped: 0, rejected: 0, adjusted: 0 }),
        });
      };
    },
  });
  const { window } = dom;
  const fileInput = window.document.querySelector("[data-import-file]");
  // The declared type is right in every case, so only the name can refuse.
  const file = new window.File([EXPORT_TEXT], name, { type: "application/json" });
  Object.defineProperty(fileInput, "files", { value: [file] });
  window.document
    .querySelector("[data-import-form]")
    .dispatchEvent(new window.Event("submit", { bubbles: true, cancelable: true }));
  for (let attempt = 0; attempt < 50 && toasts.length === 0; attempt += 1) {
    await new Promise((resolve) => setTimeout(resolve, 10));
  }
  const submitDisabled = window.document.querySelector("[data-import-submit]").disabled;
  dom.window.close();
  return { toasts, sent, submitDisabled };
}

for (const name of [
  "ovumcy-export-2026-12-23.json",
  "ovumcy-export-2026-12-23 (1).json",
  "OVUMCY-EXPORT-2026-12-23.JSON",
]) {
  test(`a file named "${name}" is sent`, async () => {
    const { toasts, sent } = await restoreNamed(name);
    assert.deepEqual(sent, [EXPORT_TEXT]);
    assert.deepEqual(toasts, [{ message: "COPY-restored 0 0 0", kind: "ok" }]);
  });
}

for (const name of [
  "ovumcy-export-2026-12-23.csv",
  "ovumcy-export-2026-12-23.json.txt",
  "ovumcy-export-2026-12-23",
  "exportjson",
  ".json.exe",
]) {
  test(`a file named "${name}" is refused with what to do, and nothing is sent`, async () => {
    const { toasts, sent, submitDisabled } = await restoreNamed(name);
    assert.deepEqual(sent, []);
    assert.deepEqual(toasts, [{ message: WRONG_EXTENSION, kind: "error" }]);
    assert.equal(submitDisabled, false, "the owner can choose another file at once");
  });
}

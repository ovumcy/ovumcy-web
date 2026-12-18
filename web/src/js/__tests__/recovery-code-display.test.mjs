// The recovery code reveal groups and masks the code for display only: the
// copied and the downloaded value must stay the exact issued code, masked or
// shown, and the element's text (what the server rendered) must not change.

import test from "node:test";
import assert from "node:assert/strict";
import { readAppBundle, loadDOMWithScript } from "./_helpers.mjs";

const APP_BUNDLE = readAppBundle();
const ISSUED_CODE = "OVUM-46ME-4WXV-LCX5";

const revealPage = (scripted) => `<!doctype html><html${scripted ? " data-scripted" : ""}><head></head><body>
  <div data-recovery-code-tools data-file-title="Title" data-file-footer="Footer">
    <div class="recovery-code-reveal">
      <div id="recovery-code" data-recovery-code-value data-recovery-code-groups>${ISSUED_CODE}</div>
      <button type="button" data-recovery-code-mask-toggle data-show-label="Show code" data-hide-label="Hide code" aria-pressed="false" aria-label="Show code"></button>
    </div>
    <button type="button" data-recovery-action="copy">Copy</button>
    <button type="button" data-recovery-action="download">Download</button>
  </div>
</body></html>`;

function installRecorders(window, record) {
  window.navigator.clipboard = {
    writeText(text) {
      record.copied.push(text);
      return Promise.resolve();
    },
  };
  window.URL.createObjectURL = (blob) => {
    record.blobs.push(blob);
    return "blob:recovery-test";
  };
  window.URL.revokeObjectURL = () => {};
  window.HTMLAnchorElement.prototype.click = function () {
    record.downloads.push(this.getAttribute("download"));
  };
}

async function settle() {
  await new Promise((resolve) => setImmediate(resolve));
}

async function loadReveal(scripted = true) {
  const record = { copied: [], blobs: [], downloads: [] };
  const dom = await loadDOMWithScript(APP_BUNDLE, {
    html: revealPage(scripted),
    beforeRun(window) {
      installRecorders(window, record);
    },
  });
  return { dom, record };
}

function codeLines(text) {
  return text.split("\n").filter((line) => line.trim() !== "");
}

test("the code renders in groups, masked, with its text unchanged", async () => {
  const { dom } = await loadReveal();
  try {
    const box = dom.window.document.getElementById("recovery-code");
    const groups = box.querySelectorAll(".recovery-code-group");
    assert.equal(groups.length, 4, "OVUM-XXXX-XXXX-XXXX shows as four groups");
    assert.equal(box.textContent, ISSUED_CODE, "the grouped markup must join back to the exact code");
    assert.ok(box.hasAttribute("data-recovery-code-masked"), "the code starts masked");
    for (const group of groups) {
      assert.equal(group.getAttribute("data-recovery-code-mask"), "•".repeat(group.textContent.length));
    }
  } finally {
    dom.window.close();
  }
});

test("without the scripted root mark, which draws the toggle, the code is never masked", async () => {
  const { dom } = await loadReveal(false);
  try {
    const box = dom.window.document.getElementById("recovery-code");
    assert.equal(box.querySelectorAll(".recovery-code-group").length, 4, "the code is still grouped");
    assert.equal(box.hasAttribute("data-recovery-code-masked"), false);
    assert.equal(box.textContent, ISSUED_CODE);
  } finally {
    dom.window.close();
  }
});

test("the toggle shows and hides the code and names the next action", async () => {
  const { dom } = await loadReveal();
  try {
    const { document } = dom.window;
    const box = document.getElementById("recovery-code");
    const toggle = document.querySelector("[data-recovery-code-mask-toggle]");
    assert.equal(toggle.getAttribute("aria-label"), "Show code");

    toggle.click();
    assert.equal(box.hasAttribute("data-recovery-code-masked"), false);
    assert.equal(toggle.getAttribute("aria-pressed"), "true");
    assert.equal(toggle.getAttribute("aria-label"), "Hide code");

    toggle.click();
    assert.equal(box.hasAttribute("data-recovery-code-masked"), true);
    assert.equal(toggle.getAttribute("aria-pressed"), "false");
    assert.equal(box.textContent, ISSUED_CODE);
  } finally {
    dom.window.close();
  }
});

for (const masked of [true, false]) {
  test(`copy and download give the exact issued code while ${masked ? "masked" : "shown"}`, async () => {
    const { dom, record } = await loadReveal();
    try {
      const { document } = dom.window;
      if (!masked) {
        document.querySelector("[data-recovery-code-mask-toggle]").click();
      }
      assert.equal(document.getElementById("recovery-code").hasAttribute("data-recovery-code-masked"), masked);

      document.querySelector('[data-recovery-action="copy"]').click();
      await settle();
      assert.deepEqual(record.copied, [ISSUED_CODE]);

      document.querySelector('[data-recovery-action="download"]').click();
      await settle();
      assert.deepEqual(record.downloads, ["ovumcy-recovery-code.txt"]);
      assert.equal(record.blobs.length, 1);
      const content = await record.blobs[0].text();
      assert.deepEqual(codeLines(content), ["Title", ISSUED_CODE, "Footer"]);
    } finally {
      dom.window.close();
    }
  });
}

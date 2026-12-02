// The server stores a reading's exclusion only beside a reading. A tick saved
// before the reading was stored off while the box stayed ticked, and the next
// save (naming only the reading) left it off: the box waits for a reading.

import test from "node:test";
import assert from "node:assert/strict";
import { readAppBundle, loadDOMWithScript } from "./_helpers.mjs";

const APP_BUNDLE = readAppBundle();

function page(value, checked) {
  return `<!doctype html><html><head></head><body>
  <form><fieldset>
    <input type="text" id="calendar-bbt" name="bbt" value="${value}" data-temperature-input
      data-temperature-separator="." data-temperature-min="34" data-temperature-max="43"
      data-temperature-range-error="range">
    <input type="checkbox" id="calendar-bbt-excluded" name="bbt_excluded" value="true"
      data-bbt-excluded-toggle${checked ? " checked" : ""}>
  </fieldset></form>
</body></html>`;
}

async function withPage(html, run) {
  const dom = await loadDOMWithScript(APP_BUNDLE, { html });
  try {
    const document = dom.window.document;
    const input = document.getElementById("calendar-bbt");
    const toggle = document.getElementById("calendar-bbt-excluded");
    const type = (text) => {
      input.value = text;
      input.dispatchEvent(new dom.window.Event("input", { bubbles: true }));
    };
    return run({ input, toggle, type, form: document.querySelector("form"), FormData: dom.window.FormData });
  } finally {
    dom.window.close();
  }
}

test("the exclusion waits for a reading and opens once one is typed", async () => {
  await withPage(page("", false), ({ toggle, type }) => {
    assert.equal(toggle.disabled, true, "no reading: nothing to exclude");
    type("36.6");
    assert.equal(toggle.disabled, false);
  });
});

test("clearing the reading clears and closes a ticked exclusion", async () => {
  await withPage(page("36.6", true), ({ toggle, type, form, FormData }) => {
    assert.equal(toggle.disabled, false);
    assert.equal(toggle.checked, true);
    type("");
    assert.equal(toggle.checked, false);
    assert.equal(toggle.disabled, true);
    assert.equal(new FormData(form).has("bbt_excluded"), false);
  });
});

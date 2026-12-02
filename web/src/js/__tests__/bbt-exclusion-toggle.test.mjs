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

function detailsPage(value) {
  const detail = value ? ` value="07:15"` : "";
  return `<!doctype html><html><head></head><body>
  <form><fieldset>
    <input type="text" id="calendar-bbt" name="bbt" value="${value}" data-temperature-input
      data-temperature-separator="." data-temperature-min="34" data-temperature-max="43"
      data-temperature-range-error="range">
    <input type="checkbox" id="calendar-bbt-excluded" name="bbt_excluded" value="true" data-bbt-excluded-toggle>
    <div data-bbt-details>
      <input type="time" id="calendar-bbt-time" name="bbt_time"${detail}>
      <select id="calendar-bbt-site" name="bbt_site">
        <option value="">-</option><option value="oral"${value ? " selected" : ""}>oral</option>
      </select>
      <input type="checkbox" id="calendar-bbt-new-thermometer" name="new_thermometer" value="true"${value ? " checked" : ""}>
    </div>
  </fieldset></form>
</body></html>`;
}

test("the measurement details wait for a reading too", async () => {
  await withPage(detailsPage(""), ({ type, form }) => {
    const document = form.ownerDocument;
    const fields = ["calendar-bbt-time", "calendar-bbt-site", "calendar-bbt-new-thermometer"].map((id) =>
      document.getElementById(id)
    );
    for (const field of fields) {
      assert.equal(field.disabled, true, `${field.id}: no reading, no detail`);
    }
    type("36.6");
    for (const field of fields) {
      assert.equal(field.disabled, false, `${field.id} opens with a reading`);
    }
  });
});

test("clearing the reading clears and closes every measurement detail", async () => {
  await withPage(detailsPage("36.6"), ({ type, form, FormData }) => {
    const data = () => new FormData(form);
    assert.equal(data().get("bbt_time"), "07:15");
    assert.equal(data().get("bbt_site"), "oral");
    assert.equal(data().get("new_thermometer"), "true");
    type("");
    for (const name of ["bbt_time", "bbt_site", "new_thermometer"]) {
      assert.equal(data().has(name), false, `${name} is not sent without a reading`);
    }
    type("36.7");
    assert.equal(data().get("bbt_time"), "", "a retyped reading does not revive the cleared time");
    assert.equal(data().get("bbt_site"), "");
    assert.equal(data().has("new_thermometer"), false);
  });
});

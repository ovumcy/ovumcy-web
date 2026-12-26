// The Settings cycle form is not re-rendered after a save, so the script keeps
// the two dates it was rendered with: the start shown and the start stored,
// which differ when the stored one is later than this page's today. A save that
// left the start untouched wrote neither.
import test from "node:test";
import assert from "node:assert/strict";
import { readAppBundle, loadDOMWithScript, htmx4Detail } from "./_helpers.mjs";

const APP_BUNDLE = readAppBundle();

const PAGE = `<!doctype html><html lang="en"><body data-request-failed-message="Request failed. Please try again.">
  <div data-settings-sections>
    <details id="settings-cycle" data-settings-cycle-form data-settings-section open>
      <form hx-patch="/api/v1/users/current/cycle" data-settings-draft-form="cycle">
        <input type="hidden" name="last_period_start_shown" value="2026-03-15">
        <input type="hidden" name="last_period_start_stored" value="2026-03-16">
        <input name="last_period_start" value="2026-03-15">
        <button type="submit" data-settings-cycle-save>Save</button>
      </form>
    </details>
  </div>
</body></html>`;

test("a settings save moves the stored start only when it changed the start", async () => {
  const dom = await loadDOMWithScript(APP_BUNDLE, { html: PAGE, url: "https://ovumcy.test/settings" });
  try {
    const { window } = dom;
    const form = window.document.querySelector("form");
    const field = (name) => form.querySelector(`input[name="${name}"]`);
    const save = () => {
      const body = new window.URLSearchParams(new window.FormData(form));
      const detail = htmx4Detail({ elt: form, target: form, successful: true, request: { body } });
      detail.ctx.status = "swapped";
      form.dispatchEvent(new window.CustomEvent("htmx:finally:request", { bubbles: true, detail }));
    };

    save();
    assert.equal(field("last_period_start_shown").value, "2026-03-15");
    assert.equal(field("last_period_start_stored").value, "2026-03-16", "an untouched start was not written");

    field("last_period_start").value = "2026-03-10";
    save();
    assert.equal(field("last_period_start_shown").value, "2026-03-10");
    assert.equal(field("last_period_start_stored").value, "2026-03-10");
  } finally {
    dom.window.close();
  }
});

// base_<name> is what each control was rendered with; the server writes only
// what differs from it, so an accepted save moves it to what was sent.
const BASE_PAGE = `<!doctype html><html lang="en"><body data-request-failed-message="Request failed. Please try again.">
  <form hx-patch="/api/v1/users/current/tracking">
    <input type="hidden" name="base_track_bbt" value="false">
    <input type="hidden" name="base_temperature_unit" value="c">
    <input type="checkbox" name="track_bbt" value="true">
    <select name="temperature_unit"><option value="c" selected>C</option><option value="f">F</option></select>
    <button type="submit">Save</button>
  </form>
</body></html>`;

test("an accepted settings save becomes the base of the next one", async () => {
  const dom = await loadDOMWithScript(APP_BUNDLE, { html: BASE_PAGE, url: "https://ovumcy.test/settings" });
  try {
    const { window } = dom;
    const form = window.document.querySelector("form");
    const bases = () => ["track_bbt", "temperature_unit"].map((name) => form.querySelector(`[name="base_${name}"]`).value);
    const formBody = () => new window.URLSearchParams(new window.FormData(form));
    const finish = (body, successful) => {
      const detail = htmx4Detail({ elt: form, target: form, successful, request: { body } });
      if (successful) {
        detail.ctx.status = "swapped";
      }
      form.dispatchEvent(new window.CustomEvent("htmx:finally:request", { bubbles: true, detail }));
    };

    form.querySelector('[name="track_bbt"]').checked = true;
    form.querySelector('[name="temperature_unit"]').value = "f";
    const queued = formBody();
    finish(formBody(), false);
    assert.deepEqual(bases(), ["false", "c"], "a refused save moves nothing");
    finish(formBody(), true);
    assert.deepEqual(bases(), ["true", "f"]);

    // Built while the first save ran, sent after it.
    form.dispatchEvent(new window.CustomEvent("htmx:before:request", {
      bubbles: true,
      cancelable: true,
      detail: htmx4Detail({ elt: form, target: form, request: { body: queued } }),
    }));
    assert.equal(queued.get("base_track_bbt"), "true");
    assert.equal(queued.get("base_temperature_unit"), "f");

    form.querySelector('[name="track_bbt"]').checked = false;
    finish(formBody(), true);
    assert.deepEqual(bases(), ["false", "f"], "an unticked box is absent from the body");
  } finally {
    dom.window.close();
  }
});

// A correction of the start takes the logged days shown at the old one along.
// The form keeps what an accepted answer says it holds now.
test("the days shown at the old start follow the server's answer, also into a waiting save", async () => {
  const html = PAGE.replace("<input name=", '<input type="hidden" name="shown_start_days" value="old"><input name=');
  const dom = await loadDOMWithScript(APP_BUNDLE, { html, url: "https://ovumcy.test/settings" });
  try {
    const { window } = dom;
    const form = window.document.querySelector("form");
    const field = form.querySelector('input[name="shown_start_days"]');
    const body = () => new window.URLSearchParams(new window.FormData(form));
    const waiting = body();
    const save = (answer) => {
      const detail = htmx4Detail({ elt: form, target: form, xhr: { status: 200, getResponseHeader: (name) => answer[name] ?? null }, request: { body: body() } });
      detail.ctx.status = "swapped";
      form.dispatchEvent(new window.CustomEvent("htmx:finally:request", { bubbles: true, detail }));
    };

    save({});
    assert.equal(field.value, "old", "an answer that says nothing leaves what the page was shown");
    save({ "X-Ovumcy-Start-Days-Shown": "new" });
    assert.equal(field.value, "new");

    form.dispatchEvent(new window.CustomEvent("htmx:before:request", {
      bubbles: true,
      cancelable: true,
      detail: htmx4Detail({ elt: form, target: form, request: { body: waiting } }),
    }));
    assert.equal(waiting.get("shown_start_days"), "new");
  } finally {
    dom.window.close();
  }
});

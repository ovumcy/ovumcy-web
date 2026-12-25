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

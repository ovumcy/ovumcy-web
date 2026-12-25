// A Settings card that replaces itself with the server's answer carries over
// what is typed in its other forms, and a refused form gets its own text back.

import test from "node:test";
import assert from "node:assert/strict";

import { htmx4Detail, loadDOMWithScript, readAppBundle } from "./_helpers.mjs";

const APP_BUNDLE = readAppBundle();
const HOOK = "https://hooks.example.test/typed";

const card = ({ account = "a", error = "", shown = "old" } = {}) => `<details id="settings-egress" open><summary>Card</summary>
  <form id="hook" hx-post="/webhook" data-settings-typed-form>
    <input type="hidden" name="shown_webhook" value="${shown}">
    <input type="hidden" name="day_form_account" value="${account}">
    <input type="url" name="webhook_url" value="">
    <input type="checkbox" name="webhook_enabled" value="true" checked>
  </form>
  <form id="add" hx-post="/reminders" data-settings-typed-form>
    <input type="hidden" name="day_form_account" value="${account}">
    <input type="number" name="cycle_day" value="">
    <select name="remind_at_hour"><option value="8">8</option><option value="9" selected>9</option></select>
    <input type="text" name="label" value="">
    <button type="submit">Add</button>
  </form>
  <form id="rotate" hx-post="/calendar-feed/rotate" data-settings-calendar-feed-rotate>
    <input type="hidden" name="shown_feed" value="${shown}">
    <input type="hidden" name="day_form_account" value="${account}">
    <input type="checkbox" name="calendar_feed_period_span" value="true">
  </form>${error ? `<div class="status-error">${error}</div>` : ""}</details>`;

async function open(t) {
  const dom = await loadDOMWithScript(APP_BUNDLE, {
    html: `<!doctype html><html lang="en"><body>${card()}</body></html>`,
    url: "https://ovumcy.test/settings",
  });
  t.after(() => dom.window.close());
  const { document, FormData, CustomEvent } = dom.window;
  const field = (form, name) => document.getElementById(form).elements.namedItem(name);
  return {
    dom,
    field,
    /** Sends the add form; the returned call swaps the answer in as htmx does. */
    send() {
      const elt = document.getElementById("add");
      const target = document.getElementById("settings-egress");
      const detail = htmx4Detail({
        elt,
        target,
        swap: "outerHTML",
        request: { body: new FormData(elt) },
        xhr: { status: 200, responseText: "" },
      });
      return (answer) => {
        document.dispatchEvent(new CustomEvent("htmx:before:swap", { detail }));
        target.outerHTML = card(answer);
        document.dispatchEvent(new CustomEvent("htmx:after:swap", { detail }));
      };
    },
  };
}

test("an answer keeps the other form's text and clears its own", async (t) => {
  const page = await open(t);
  page.field("hook", "webhook_url").value = HOOK;
  page.field("hook", "webhook_enabled").checked = false;
  page.field("add", "label").value = "sent";
  page.send()();
  assert.equal(page.field("hook", "webhook_url").value, HOOK);
  assert.equal(page.field("hook", "webhook_enabled").checked, false);
  assert.equal(page.field("add", "label").value, "");
  assert.equal(page.dom.window.localStorage.length + page.dom.window.sessionStorage.length, 0);
});

test("a refused form gets its text back", async (t) => {
  const page = await open(t);
  page.field("add", "label").value = "refused";
  page.field("add", "remind_at_hour").value = "8";
  page.send()({ error: "No" });
  assert.equal(page.field("add", "label").value, "refused");
  assert.equal(page.field("add", "remind_at_hour").value, "8");
});

test("text typed after the press stays, with the focus in it", async (t) => {
  const page = await open(t);
  page.field("add", "cycle_day").value = "5";
  const answer = page.send();
  page.field("add", "label").value = "typed meanwhile";
  page.field("add", "label").focus();
  answer();
  assert.equal(page.field("add", "cycle_day").value, "");
  assert.equal(page.field("add", "label").value, "typed meanwhile");
  assert.equal(page.dom.window.document.activeElement, page.field("add", "label"));
});

test("nothing is carried into another account's card", async (t) => {
  const page = await open(t);
  page.field("hook", "webhook_url").value = HOOK;
  page.send()({ account: "b" });
  assert.equal(page.field("hook", "webhook_url").value, "");
});

test("an untouched card asks nothing on the way out, a typed one does", async (t) => {
  const page = await open(t);
  const asks = () => {
    const event = new page.dom.window.Event("beforeunload", { cancelable: true });
    page.dom.window.dispatchEvent(event);
    return event.defaultPrevented;
  };
  assert.equal(asks(), false);
  page.field("add", "remind_at_hour").value = "8";
  assert.equal(asks(), true);
});

// A form that was not sent keeps the fingerprint its text was typed against, so
// a settings change made elsewhere is still refused when it is saved.
for (const [who, attribute, kept] of [
  ["another form", "", "old"],
  ["the endpoint removal", "data-settings-webhook-remove", "new"],
]) {
  test(`after ${who} is sent, typed text keeps the ${kept} fingerprint`, async (t) => {
    const page = await open(t);
    const shown = () => page.field("hook", "shown_webhook");
    page.dom.window.document.getElementById("add").toggleAttribute(attribute || "data-other", true);
    page.field("hook", "webhook_url").value = HOOK;
    page.field("rotate", "calendar_feed_period_span").checked = true;
    page.send()({ shown: "new" });
    assert.equal(page.field("hook", "webhook_url").value, HOOK);
    assert.equal(shown().value, kept);
    // The calendar link's choices were made against the link shown then.
    assert.equal(page.field("rotate", "calendar_feed_period_span").checked, true);
    assert.equal(page.field("rotate", "shown_feed").value, "old");
  });
}

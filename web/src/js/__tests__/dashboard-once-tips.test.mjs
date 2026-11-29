// Once-tips are recorded on the account, not in the browser. The server renders
// a tip only while the account has not been shown it; the page reveals it and
// posts the mark. localStorage outlived a sign-out on a shared device, so a
// legacy mark of the current account is moved to the account and removed, and
// a signed-out page removes every legacy mark.

import test from "node:test";
import assert from "node:assert/strict";
import { readAppBundle, loadDOMWithScript } from "./_helpers.mjs";

const APP_BUNDLE = readAppBundle();

function page(binding, { signedIn = true, tip = true } = {}) {
  const attrs = (signedIn ? ` data-persisted-timezone="Europe/Belgrade"` : "") + (binding === null ? "" : ` data-account-binding="${binding}"`);
  return `<!doctype html><html><head><meta name="csrf-token" content="t"></head><body${attrs}>
  <div data-dashboard-editor>
    <form data-dashboard-save-form data-dashboard-date="2026-08-12">
      <input type="hidden" name="day_form_account" value="${binding || ""}">
      ${tip ? `<p data-once-tip="dashboard-first-tour" hidden>tip</p>` : ""}
    </form>
  </div>
</body></html>`;
}

async function load(html, stored, { ok = true } = {}) {
  const posts = [];
  const dom = await loadDOMWithScript(APP_BUNDLE, {
    html,
    url: "https://ovumcy.test/dashboard",
    beforeRun: (window) => {
      window.fetch = (url, options) => {
        if (String(url).includes("/once-tips")) {
          posts.push({ url: String(url), options });
        }
        return Promise.resolve({ ok, status: ok ? 204 : 500, headers: { get: () => null }, text: () => Promise.resolve("") });
      };
      for (const [key, value] of stored) {
        window.localStorage.setItem(key, value);
      }
    },
  });
  await new Promise((resolve) => setTimeout(resolve, 0));
  return { dom, posts };
}

function storedKeys(dom) {
  const keys = [];
  for (let i = 0; i < dom.window.localStorage.length; i++) {
    keys.push(dom.window.localStorage.key(i));
  }
  return keys.sort();
}

const tipHidden = (dom) => dom.window.document.querySelector("[data-once-tip]").hasAttribute("hidden");

test("a rendered tip is revealed and recorded on the account, with nothing written locally", async () => {
  const { dom, posts } = await load(page("acct-a"), []);
  try {
    assert.equal(tipHidden(dom), false);
    assert.equal(posts.length, 1);
    assert.equal(posts[0].url, "/api/v1/users/current/once-tips");
    assert.equal(posts[0].options.method, "POST");
    assert.equal(posts[0].options.body, "tip=dashboard-first-tour");
    assert.equal(posts[0].options.headers["X-CSRF-Token"], "t");
    assert.equal(posts[0].options.headers["X-Ovumcy-Day-Form-Account"], "acct-a");
    assert.deepEqual(storedKeys(dom), []);
  } finally {
    dom.window.close();
  }
});

test("a second account on the same browser still sees the once-tip", async () => {
  // The first account's legacy mark is in this browser; the server rendered
  // the tip for the second account because that account has not been shown it.
  const { dom, posts } = await load(page("acct-b"), [["ovumcy_once_tip:acct-a:dashboard-first-tour", "1"]]);
  try {
    assert.equal(tipHidden(dom), false, "another account's mark must not hide the tip");
    assert.equal(posts.length, 1, "only the second account's own reveal is recorded");
    assert.equal(posts[0].options.headers["X-Ovumcy-Day-Form-Account"], "acct-b");
    assert.deepEqual(storedKeys(dom), ["ovumcy_once_tip:acct-a:dashboard-first-tour"], "another account's key is left to the signed-out cleanup");
  } finally {
    dom.window.close();
  }
});

test("a legacy mark of the current account is moved to the account, then removed", async () => {
  const { dom, posts } = await load(page("acct-a"), [["ovumcy_once_tip:acct-a:dashboard-first-tour", "1"]]);
  try {
    assert.equal(tipHidden(dom), true, "a tip this account was already shown stays hidden");
    assert.equal(posts.length, 1);
    assert.equal(posts[0].options.body, "tip=dashboard-first-tour");
    assert.deepEqual(storedKeys(dom), []);
  } finally {
    dom.window.close();
  }
});

test("a legacy mark the server did not record is kept for the next page", async () => {
  const { dom, posts } = await load(page("acct-a", { tip: false }), [["ovumcy_once_tip:acct-a:sex-section-settings", "1"]], { ok: false });
  try {
    assert.equal(posts.length, 1);
    assert.equal(posts[0].options.body, "tip=sex-section-settings");
    assert.deepEqual(storedKeys(dom), ["ovumcy_once_tip:acct-a:sex-section-settings"]);
  } finally {
    dom.window.close();
  }
});

test("a signed-out page removes every once-tip mark and nothing else", async () => {
  const { dom, posts } = await load(page(null, { signedIn: false, tip: false }), [
    ["ovumcy_once_tip:acct-a:dashboard-first-tour", "1"],
    ["ovumcy_once_tip:cervical-mucus-explainer", "1"],
    ["ovumcy_theme", "dark"],
  ]);
  try {
    assert.equal(posts.length, 0, "a signed-out page records nothing");
    assert.deepEqual(storedKeys(dom), ["ovumcy_theme"], "the theme preference is the anchor: a cleanup that ran wild would remove it too");
  } finally {
    dom.window.close();
  }
});

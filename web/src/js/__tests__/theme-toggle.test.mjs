import test from "node:test";
import assert from "node:assert/strict";

import { loadDOMWithScript, readAppBundle } from "./_helpers.mjs";

const APP_BUNDLE = readAppBundle();

function page(withInterfaceCard) {
  return `<!doctype html>
<html lang="en" data-theme="light" data-scripted><head><meta name="csrf-token" content="t"></head>
<body>
  <button type="button" data-theme-toggle aria-pressed="false" aria-label="Dark theme">toggle</button>
  ${
    withInterfaceCard
      ? `<form action="/api/v1/users/current/interface" method="post"
        data-settings-draft-form="interface" data-settings-interface-form>
        <label data-settings-interface-language-option="en" data-selected="true"><input type="radio" name="language" value="en" checked></label>
        <label data-settings-interface-theme-option="light" data-selected="false"><input type="radio" name="theme" value="light" checked></label>
        <label data-settings-interface-theme-option="dark" data-selected="false"><input type="radio" name="theme" value="dark"></label>
        <label data-settings-interface-theme-option="system" data-selected="false"><input type="radio" name="theme" value="system"></label>
        <button type="submit" data-settings-interface-save>Save</button>
        <button type="button" data-settings-interface-discard>Discard</button>
      </form>`
      : ""
  }
</body></html>`;
}

async function load(withInterfaceCard) {
  const dom = await loadDOMWithScript(APP_BUNDLE, {
    html: page(withInterfaceCard),
    url: withInterfaceCard ? "https://ovumcy.test/settings" : "https://ovumcy.test/login",
    beforeRun: (window) => window.localStorage.setItem("ovumcy_theme", "light"),
  });
  return dom;
}

test("the header switch flips the theme, stores it and reports the state", async () => {
  const dom = await load(false);
  const { document } = dom.window;
  const toggle = document.querySelector("[data-theme-toggle]");

  toggle.click();
  await new Promise((resolve) => setTimeout(resolve, 0));
  assert.equal(document.documentElement.getAttribute("data-theme"), "dark");
  assert.equal(dom.window.localStorage.getItem("ovumcy_theme"), "dark");
  assert.equal(toggle.getAttribute("aria-pressed"), "true");

  toggle.click();
  await new Promise((resolve) => setTimeout(resolve, 0));
  assert.equal(document.documentElement.getAttribute("data-theme"), "light");
  assert.equal(toggle.getAttribute("aria-pressed"), "false");
  dom.window.close();
});

// A flip from the header is already saved, so the Interface card adopts it as
// its baseline: no unsaved draft, no leave prompt, and Discard keeps it.
test("on the settings page the interface card follows the switch and stays clean", async () => {
  const dom = await load(true);
  const { document } = dom.window;
  const form = document.querySelector("form[data-settings-interface-form]");

  document.querySelector("[data-theme-toggle]").click();
  assert.equal(document.querySelector('input[name="theme"][value="dark"]').checked, true);
  assert.notEqual(form.dataset.settingsDraftDirty, "true");

  document.querySelector("[data-settings-interface-discard]").click();
  assert.equal(document.documentElement.getAttribute("data-theme"), "dark");
  dom.window.close();
});

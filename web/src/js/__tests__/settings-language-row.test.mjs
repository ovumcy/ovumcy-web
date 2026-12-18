// On a phone the Interface card folds its language chips behind one
// «Language · Name — Change» row. Folding is a load-time decision bounded to
// the phone breakpoint; the row's button opens and closes the chips and keeps
// aria-expanded true to what is drawn.

import test from "node:test";
import assert from "node:assert/strict";
import { readdirSync, readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import path from "node:path";

import { loadDOMWithScript } from "./_helpers.mjs";

const here = path.dirname(fileURLToPath(import.meta.url));
const jsRoot = path.resolve(here, "..");

const APP_SOURCE = readdirSync(path.join(jsRoot, "app"))
  .filter((name) => name.endsWith(".js"))
  .sort()
  .map((name) => readFileSync(path.join(jsRoot, "app", name), "utf8").trimEnd())
  .join("\n\n");

function page() {
  return `<!doctype html><html lang="ru"><head></head><body>
    <form data-settings-interface-form>
      <section data-settings-language-panel>
        <p class="settings-interface-language-label">Язык</p>
        <div data-scripted-only>
          <p id="current">Язык · <span data-settings-language-current>Русский</span></p>
          <button type="button" data-settings-language-expand aria-expanded="false" aria-controls="opts">Изменить</button>
        </div>
        <div id="opts" role="radiogroup">
          <label data-settings-interface-language-option="ru" data-settings-language-name="Русский"><input type="radio" name="language" value="ru" checked><span class="chip">RU</span></label>
          <label data-settings-interface-language-option="en" data-settings-language-name="English"><input type="radio" name="language" value="en"><span class="chip">EN</span></label>
        </div>
      </section>
    </form>
  </body></html>`;
}

async function load(phone) {
  return loadDOMWithScript(APP_SOURCE, {
    html: page(),
    url: "https://ovumcy.test/settings",
    beforeRun: (window) => {
      window.matchMedia = (query) => ({
        matches: phone && query === "(max-width: 640px)",
        media: query,
        addEventListener() {},
        removeEventListener() {},
        addListener() {},
        removeListener() {},
      });
    },
  });
}

function parts(dom) {
  const { document } = dom.window;
  return {
    panel: document.querySelector("[data-settings-language-panel]"),
    button: document.querySelector("[data-settings-language-expand]"),
    current: document.querySelector("[data-settings-language-current]"),
    english: document.querySelector('input[value="en"]'),
  };
}

test("a phone loads with the chips folded behind the row", async () => {
  const { panel, button } = parts(await load(true));
  assert.equal(panel.hasAttribute("data-collapsed"), true);
  assert.equal(button.getAttribute("aria-expanded"), "false");
});

test("a wide screen never folds the chips", async () => {
  const { panel, button } = parts(await load(false));
  assert.equal(panel.hasAttribute("data-collapsed"), false);
  assert.equal(button.getAttribute("aria-expanded"), "true");
});

test("the row's button opens the chips, focuses the chosen one, and folds them again", async () => {
  const dom = await load(true);
  const { panel, button } = parts(dom);
  button.click();
  assert.equal(panel.hasAttribute("data-collapsed"), false);
  assert.equal(button.getAttribute("aria-expanded"), "true");
  assert.equal(dom.window.document.activeElement, dom.window.document.querySelector('input[value="ru"]'));
  button.click();
  assert.equal(panel.hasAttribute("data-collapsed"), true);
  assert.equal(button.getAttribute("aria-expanded"), "false");
});

test("picking a language names it in the row", async () => {
  const dom = await load(true);
  const { button, current, english } = parts(dom);
  button.click();
  english.checked = true;
  english.dispatchEvent(new dom.window.Event("change", { bubbles: true }));
  assert.equal(current.textContent, "English");
});

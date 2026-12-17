import test from "node:test";
import assert from "node:assert/strict";

import { loadDOMWithScript, readAppBundle } from "./_helpers.mjs";

const APP_BUNDLE = readAppBundle();

// Wide screens show one settings section beside the sticky index. The script
// marks the current card ([data-settings-current]) and its index link
// (aria-current); the stylesheet hides the rest only once the stack carries
// [data-settings-single], which only the script sets. These cases pin which
// card is current: the hash target's (deep link, index click, back/forward),
// else the first.
function settingsPage() {
  return `<!doctype html>
<html lang="en"><head><meta name="csrf-token" content="test-token"></head>
<body>
  <section data-settings-sections>
    <nav class="settings-section-nav" data-settings-section-nav aria-label="Settings">
      <a href="#settings-cycle" class="settings-section-nav-link">Cycle</a>
      <a href="#settings-interface" class="settings-section-nav-link">Interface</a>
      <a href="#settings-account" class="settings-section-nav-link">Account</a>
    </nav>
    <details id="settings-cycle" class="card settings-section" data-settings-section open>
      <summary class="settings-section-summary"><h2>Cycle</h2></summary>
    </details>
    <details id="settings-interface" class="card settings-section" data-settings-section open>
      <summary class="settings-section-summary"><h2>Interface</h2></summary>
      <div id="settings-interface-status" class="settings-status-anchor"></div>
    </details>
    <details id="settings-account" class="card settings-section" data-settings-section open>
      <summary class="settings-section-summary"><h2>Account</h2></summary>
    </details>
  </section>
</body></html>`;
}

function current(document) {
  const cards = [...document.querySelectorAll("[data-settings-current]")].map((node) => node.id);
  const links = [...document.querySelectorAll("[aria-current]")].map((node) => node.getAttribute("href"));
  return { cards, links };
}

test("without a hash the first section is current and the stack opts in", async () => {
  const dom = await loadDOMWithScript(APP_BUNDLE, { html: settingsPage(), url: "https://ovumcy.test/settings" });
  const { document } = dom.window;
  assert.ok(document.querySelector("[data-settings-sections]").hasAttribute("data-settings-single"));
  assert.deepEqual(current(document), { cards: ["settings-cycle"], links: ["#settings-cycle"] });
  dom.window.close();
});

test("a deep link to a block inside a card makes that card current", async () => {
  const dom = await loadDOMWithScript(APP_BUNDLE, {
    html: settingsPage(),
    url: "https://ovumcy.test/settings#settings-interface-status",
  });
  assert.deepEqual(current(dom.window.document), { cards: ["settings-interface"], links: ["#settings-interface"] });
  dom.window.close();
});

test("an index click selects its card before the jump, and hashchange follows history", async () => {
  const dom = await loadDOMWithScript(APP_BUNDLE, { html: settingsPage(), url: "https://ovumcy.test/settings" });
  const { window } = dom;
  const { document } = window;
  document.querySelector('a[href="#settings-account"]').dispatchEvent(
    new window.MouseEvent("click", { bubbles: true, cancelable: true })
  );
  assert.deepEqual(current(document), { cards: ["settings-account"], links: ["#settings-account"] });

  window.history.replaceState(null, "", "#settings-interface");
  window.dispatchEvent(new window.HashChangeEvent("hashchange"));
  assert.deepEqual(current(document), { cards: ["settings-interface"], links: ["#settings-interface"] });
  dom.window.close();
});

test("a card that replaces itself arrives shown and is re-marked current", async () => {
  const dom = await loadDOMWithScript(APP_BUNDLE, { html: settingsPage(), url: "https://ovumcy.test/settings#settings-interface" });
  const { document } = dom.window;
  const old = document.getElementById("settings-interface");
  const fresh = old.cloneNode(true);
  fresh.removeAttribute("data-settings-current");
  fresh.removeAttribute("data-settings-other");
  old.replaceWith(fresh);
  assert.equal(fresh.hasAttribute("data-settings-other"), false, "an unmarked swapped card is not hidden");
  assert.equal(document.getElementById("settings-cycle").hasAttribute("data-settings-other"), true);
  dom.window.document.dispatchEvent(new dom.window.Event("DOMContentLoaded"));
  assert.deepEqual(current(document), { cards: ["settings-interface"], links: ["#settings-interface"] });
  dom.window.close();
});

test("every card stays rendered open in the markup the script leaves", async () => {
  const dom = await loadDOMWithScript(APP_BUNDLE, { html: settingsPage(), url: "https://ovumcy.test/settings#settings-account" });
  const cards = [...dom.window.document.querySelectorAll("details[data-settings-section]")];
  assert.equal(cards.length, 3);
  for (const card of cards) {
    assert.equal(card.hasAttribute("hidden"), false, `${card.id} must not be hidden by attribute`);
  }
  dom.window.close();
});

test("back to the hashless entry makes the first card current again", async () => {
  const dom = await loadDOMWithScript(APP_BUNDLE, { html: settingsPage(), url: "https://ovumcy.test/settings#settings-account" });
  const { window } = dom;
  assert.deepEqual(current(window.document), { cards: ["settings-account"], links: ["#settings-account"] });
  window.history.replaceState(null, "", "/settings");
  window.dispatchEvent(new window.HashChangeEvent("hashchange"));
  assert.deepEqual(current(window.document), { cards: ["settings-cycle"], links: ["#settings-cycle"] });
  dom.window.close();
});

test("a bare /settings after a form submit reopens the card it was sent from", async () => {
  const dom = await loadDOMWithScript(APP_BUNDLE, { html: settingsPage(), url: "https://ovumcy.test/settings" });
  dom.window.sessionStorage.setItem("ovumcy.settings.return-section", "settings-account");
  dom.window.document.querySelector("[data-settings-sections]").removeAttribute("data-settings-current-id");
  dom.window.document.dispatchEvent(new dom.window.Event("DOMContentLoaded"));
  assert.deepEqual(current(dom.window.document), { cards: ["settings-account"], links: ["#settings-account"] });
  assert.equal(dom.window.sessionStorage.getItem("ovumcy.settings.return-section"), null, "the id is spent once");
  dom.window.close();
});

test("a card holding unsaved edits is not hidden when another is selected", async () => {
  const html = settingsPage().replace(
    '<summary class="settings-section-summary"><h2>Cycle</h2></summary>',
    '<summary class="settings-section-summary"><h2>Cycle</h2></summary><form data-settings-draft-form></form>'
  );
  const dom = await loadDOMWithScript(APP_BUNDLE, { html, url: "https://ovumcy.test/settings" });
  const { window } = dom;
  window.document.querySelector("form[data-settings-draft-form]").dataset.settingsDraftDirty = "true";
  window.document.querySelector('a[href="#settings-account"]').dispatchEvent(
    new window.MouseEvent("click", { bubbles: true, cancelable: true })
  );
  assert.deepEqual(current(window.document), { cards: ["settings-account"], links: ["#settings-account"] });
  assert.equal(window.document.getElementById("settings-cycle").hasAttribute("data-settings-other"), false);
  assert.equal(window.document.getElementById("settings-interface").hasAttribute("data-settings-other"), true);
  dom.window.close();
});

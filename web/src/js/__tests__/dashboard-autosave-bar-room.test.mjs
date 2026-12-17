// On a phone the save bar floats over the journal's last controls, and its
// height follows what it says: the positive-test sentence runs to several
// lines. The card reserves room under those controls from the bar's measured
// height (--autosave-bar-room, read by input.css), so a taller bar never
// covers the last chips.

import test from "node:test";
import assert from "node:assert/strict";
import { readAppBundle, loadDOMWithScript } from "./_helpers.mjs";

const APP_BUNDLE = readAppBundle();

function page() {
  return `<!doctype html><html><head><meta name="csrf-token" content="unit-test-token"></head><body>
  <div data-dashboard-editor>
    <section class="card dashboard-journal-card">
      <form data-dashboard-save-form data-dashboard-date="2026-08-12" data-today-entry-exists="false">
        <input type="hidden" name="csrf_token" value="unit-test-token">
        <div class="dashboard-autosave-bar">
          <div class="dashboard-autosave-indicator" data-dashboard-autosave-indicator data-autosave-state="idle" aria-live="polite"></div>
        </div>
      </form>
    </section>
  </div>
</body></html>`;
}

async function load({ withObserver = true } = {}) {
  const observers = [];
  const dom = await loadDOMWithScript(APP_BUNDLE, {
    html: page(),
    beforeRun: (window) => {
      if (!withObserver) {
        delete window.ResizeObserver;
        return;
      }
      window.ResizeObserver = class {
        constructor(callback) {
          this.callback = callback;
          this.targets = [];
          observers.push(this);
        }
        observe(target) {
          this.targets.push(target);
        }
        disconnect() {}
      };
    },
  });
  return { dom, observers };
}

function setBarHeight(document, height) {
  const bar = document.querySelector(".dashboard-autosave-bar");
  bar.getBoundingClientRect = () => ({ height, width: 360, top: 0, left: 0, right: 360, bottom: height, x: 0, y: 0 });
  return bar;
}

function barObservers(observers, bar) {
  return observers.filter((entry) => entry.targets.includes(bar));
}

test("the journal card reserves the save bar's measured height, rounded up", async () => {
  const { dom, observers } = await load();
  try {
    const document = dom.window.document;
    const bar = setBarHeight(document, 151.2);
    const [observer] = barObservers(observers, bar);
    assert.ok(observer, "the save bar is observed for size changes");

    observer.callback([]);
    const card = document.querySelector(".dashboard-journal-card");
    assert.equal(card.style.getPropertyValue("--autosave-bar-room"), "152px");

    setBarHeight(document, 64);
    observer.callback([]);
    assert.equal(card.style.getPropertyValue("--autosave-bar-room"), "64px", "the reserve follows the bar back down");
  } finally {
    dom.window.close();
  }
});

test("the bar is observed exactly once", async () => {
  const { dom, observers } = await load();
  try {
    const bar = dom.window.document.querySelector(".dashboard-autosave-bar");
    assert.equal(barObservers(observers, bar).length, 1);
  } finally {
    dom.window.close();
  }
});

test("without ResizeObserver the card keeps the CSS fallback reserve", async () => {
  const { dom } = await load({ withObserver: false });
  try {
    const card = dom.window.document.querySelector(".dashboard-journal-card");
    assert.equal(card.style.getPropertyValue("--autosave-bar-room"), "");
  } finally {
    dom.window.close();
  }
});

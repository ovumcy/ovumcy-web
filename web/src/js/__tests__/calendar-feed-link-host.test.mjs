// Without PUBLIC_BASE_URL the server reveals the calendar feed link as a bare
// path. The page completes it from the address the browser has open, and drops
// the note that asks the owner to add the host by hand.

import test from "node:test";
import assert from "node:assert/strict";
import { readAppBundle, loadDOMWithScript } from "./_helpers.mjs";

const APP_BUNDLE = readAppBundle();
const PATH = "/calendar/feed/selectorverifier.ics";

test("ASVS V1.2.2: a link without a host is completed from the page's own origin", async () => {
  const dom = await loadDOMWithScript(APP_BUNDLE, {
    url: "https://home.example:8443/settings/calendar-feed",
    html: `<!doctype html><html><head></head><body>
      <div data-calendar-feed-url data-calendar-feed-no-host>${PATH}</div>
      <p data-calendar-feed-host-note>Add the host</p>
    </body></html>`,
  });
  try {
    const { document } = dom.window;
    assert.equal(document.querySelector("[data-calendar-feed-url]").textContent, `https://home.example:8443${PATH}`);
    assert.equal(document.querySelector("[data-calendar-feed-host-note]").hidden, true);
  } finally {
    dom.window.close();
  }
});

test("a link that already names the configured host is left alone", async () => {
  const dom = await loadDOMWithScript(APP_BUNDLE, {
    url: "https://other.example/settings/calendar-feed",
    html: `<!doctype html><html><head></head><body>
      <div data-calendar-feed-url>https://ovumcy.example${PATH}</div>
    </body></html>`,
  });
  try {
    const link = dom.window.document.querySelector("[data-calendar-feed-url]");
    assert.equal(link.textContent, `https://ovumcy.example${PATH}`);
  } finally {
    dom.window.close();
  }
});

// WEB-597: htmx 4 initialises from a setTimeout, and app.js is a separate
// deferred script that may run after it, or not at all. The htmx bundle must
// therefore guard itself: run alone, with no app.js, a DELETE that fires the
// moment htmx processes the page (hx-trigger="load") keeps the password in its
// body, never in the URL.

import test from "node:test";
import assert from "node:assert/strict";
import { readHtmxBundle, loadDOMWithScript } from "./_helpers.mjs";

const HTMX_BUNDLE = readHtmxBundle();
const SECRET = "probe-password-597";

test("the htmx bundle alone keeps a load-triggered DELETE's fields out of the URL", async () => {
  const sent = [];
  const dom = await loadDOMWithScript(HTMX_BUNDLE, {
    html: `<!doctype html><html><head></head><body>
      <form action="/api/v1/users/current" method="post" hx-delete="/api/v1/users/current" hx-trigger="load" hx-swap="none">
        <input type="hidden" name="csrf_token" value="csrf-597">
        <input type="hidden" name="username" value="owner@example.test">
        <input type="password" name="password" value="${SECRET}">
      </form>
    </body></html>`,
    beforeRun(window) {
      window.fetch = async (url, request) => {
        sent.push({ url: String(url), method: request.method, body: String(request.body) });
        return new Response(null, { status: 204 });
      };
      // htmx 4 calls XPathExpression.evaluate(node) with no result type, which
      // browsers default to ANY_TYPE and jsdom refuses.
      const evaluate = window.XPathExpression.prototype.evaluate;
      window.XPathExpression.prototype.evaluate = function (node, type = 0, result = null) {
        return evaluate.call(this, node, type, result);
      };
    },
  });
  try {
    for (let i = 0; i < 50 && sent.length === 0; i++) {
      await new Promise((resolve) => setTimeout(resolve, 10));
    }
    assert.equal(sent.length, 1, "the load trigger sent one request");
    const [request] = sent;
    assert.equal(request.method.toUpperCase(), "DELETE");
    assert.doesNotMatch(request.url, /password|username|csrf_token|\?/);
    const body = new URLSearchParams(request.body);
    assert.equal(body.get("password"), SECRET);
    assert.equal(body.get("csrf_token"), "csrf-597");
    assert.equal(dom.window.htmx.config.history, false);
  } finally {
    dom.window.close();
  }
});

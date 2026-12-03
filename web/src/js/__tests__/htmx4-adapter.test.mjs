// The htmx 4 adapter (web/src/js/htmx-setup.js, which ships inside the htmx
// bundle, and web/src/js/app/05-htmx-events.js): a DELETE must keep its fields
// out of the URL (htmx 4 moves them into the query string, as it does for a
// GET), and a request context whose target a swap replaced must resolve to the
// node now on the page.

import test from "node:test";
import assert from "node:assert/strict";
import { readAppBundle, readHtmxSetup, loadDOMWithScript, htmx4Detail } from "./_helpers.mjs";

const SCRIPTS = `${readHtmxSetup()}\n;${readAppBundle()}`;

const ACCOUNT_PAGE = `<!doctype html><html><head>
  <meta name="csrf-token" content="csrf-token-abc-123">
</head><body>
  <form id="account" hx-delete="/api/v1/users/current">
    <input type="password" name="password" value="correct horse">
  </form>
</body></html>`;

function loadAccountPage() {
  return loadDOMWithScript(SCRIPTS, {
    html: ACCOUNT_PAGE,
    beforeRun(window) {
      window.htmx = { config: {} };
    },
  });
}

// What htmx 4 hands config:request: the form's fields as the request body.
function requestDetail(window, form, method) {
  return htmx4Detail({ elt: form, request: { method, body: new window.FormData(form), headers: {} } });
}

function fire(window, target, name, detail) {
  target.dispatchEvent(new window.CustomEvent(name, { detail, bubbles: true }));
}

test("a DELETE leaves config:request with an empty body and gets its fields back on before:request", async () => {
  const dom = await loadAccountPage();
  try {
    const { window } = dom;
    const form = window.document.getElementById("account");
    const detail = requestDetail(window, form, "DELETE");

    fire(window, form, "htmx:config:request", detail);
    const lifted = detail.ctx.request.body;
    assert.ok(lifted instanceof window.FormData, "htmx still gets a FormData to serialise");
    assert.deepEqual([...lifted.keys()], [], "nothing is left for htmx to move into the URL");

    fire(window, form, "htmx:before:request", detail);
    const sent = detail.ctx.request.body;
    assert.ok(sent instanceof window.URLSearchParams, "the request goes out with a form-encoded body");
    assert.equal(sent.get("password"), "correct horse");
    assert.equal(sent.get("csrf_token"), "csrf-token-abc-123", "the token added by the other listeners is in the restored body");
  } finally {
    dom.window.close();
  }
});

test("a GET never gets the csrf token in its body", async () => {
  const dom = await loadAccountPage();
  try {
    const { window } = dom;
    const form = window.document.getElementById("account");
    const get = requestDetail(window, form, "GET");
    fire(window, form, "htmx:config:request", get);
    assert.equal(get.ctx.request.body.get("csrf_token"), null, "a GET's fields end up in the URL, so no token");
    assert.equal(get.ctx.request.headers["X-CSRF-Token"], "csrf-token-abc-123", "the header still rides along");
  } finally {
    dom.window.close();
  }
});

test("a PUT and a POST keep their body", async () => {
  const dom = await loadAccountPage();
  try {
    const { window } = dom;
    const form = window.document.getElementById("account");

    for (const method of ["PUT", "POST"]) {
      const detail = requestDetail(window, form, method);
      const original = detail.ctx.request.body;
      fire(window, form, "htmx:config:request", detail);
      fire(window, form, "htmx:before:request", detail);
      assert.equal(detail.ctx.request.body, original, `${method} body is the same object`);
      assert.equal(original.get("password"), "correct horse");
      assert.equal(original.get("csrf_token"), "csrf-token-abc-123");
    }
  } finally {
    dom.window.close();
  }
});

const TOGGLE_FIELD = `<div><input type="password" name="password"><button type="button" data-password-toggle>Show</button></div>`;

test("an after:swap whose context holds the replaced node reaches the node that took its place", async () => {
  const dom = await loadDOMWithScript(SCRIPTS, {
    html: `<!doctype html><html><head></head><body><section id="panel"><p>old</p></section></body></html>`,
    beforeRun(window) {
      window.htmx = { config: {} };
    },
  });
  try {
    const { window } = dom;
    const { document } = window;
    const replaced = document.getElementById("panel");
    // An outerHTML swap: the context keeps the old node, which has left the page.
    replaced.outerHTML = `<section id="panel">${TOGGLE_FIELD}</section>`;
    assert.equal(replaced.isConnected, false);
    const fresh = document.getElementById("panel");
    const button = fresh.querySelector("[data-password-toggle]");
    assert.equal(button.dataset.passwordToggleBound, undefined);

    fire(window, fresh, "htmx:after:swap", htmx4Detail({ target: replaced, swap: "outerHTML", successful: true }));

    assert.equal(button.dataset.passwordToggleBound, "1", "the toggle in the new node is wired up");
    const field = fresh.querySelector("input");
    button.click();
    assert.equal(field.type, "text");
  } finally {
    dom.window.close();
  }
});

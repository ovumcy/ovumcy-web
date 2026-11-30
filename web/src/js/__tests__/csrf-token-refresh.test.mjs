// A day save that sat behind a sign-in in another tab can come back to a CSRF
// token the server no longer knows: the token idled out, or the process
// restarted, and the other tab's first page load minted a new one. This tab's
// <meta> would keep the old token forever, so every retry and every later
// autosave would be refused 403 until a reload that discards the entry.
//
// These tests pin the recovery against the shipped bundle: a refused day write
// re-reads the token from a fixed side-effect-free page (never the page the
// owner is on, which may be a shown-once surface), adopts only the <meta>
// token from a same-origin answer, never re-sends the write itself, and leaves
// everything as it was when the refresh does not work.

import test from "node:test";
import assert from "node:assert/strict";
import { readAppBundle, loadDOMWithScript, htmx4Detail } from "./_helpers.mjs";

const APP_BUNDLE = readAppBundle();

const STALE_TOKEN = "stale-token-0000000000";
const FRESH_TOKEN = "fresh-token-1111111111";
const PAGE_URL = "https://ovumcy.test/calendar";
const TYPED_NOTE = "cramps since the afternoon";
const CSRF_COPY = "That action was refused. Please try again; if it is refused again, reload the page.";
const FORBIDDEN_FRAGMENT = `<div class="status-error" data-flash-key="common.error.csrf_refused">${CSRF_COPY}</div>`;
const SHARED_FORBIDDEN_COPY = "That action was refused. Reload the page and try again.";
const SHARED_FORBIDDEN_FRAGMENT = `<div class="status-error" data-flash-key="common.error.forbidden">${SHARED_FORBIDDEN_COPY}</div>`;
const OWN_BINDING = "binding-of-the-rendering-account";
const REFUSED_TEXT = "This save was refused. Your entry is still here — try again.";

const PAGE = `<!doctype html><html><head><meta name="csrf-token" content="${STALE_TOKEN}"></head><body>
  <form
    hx-put="/api/v1/days/2026-08-11"
    data-save-feedback
    data-day-editor-form
    data-day-editor-date="2026-08-11"
    data-day-save-failed-text="Couldn't save."
    data-day-save-refused-text="${REFUSED_TEXT}"
    data-day-save-retry-label="Try again">
    <input type="hidden" name="csrf_token" value="${STALE_TOKEN}">
    <input type="hidden" name="day_form_account" value="${OWN_BINDING}">
    <textarea id="calendar-notes" name="notes">${TYPED_NOTE}</textarea>
    <button type="submit" data-save-button>Save</button>
    <div id="calendar-save-status" class="save-status" aria-live="polite"></div>
  </form>
</body></html>`;

const DASHBOARD_PAGE = `<!doctype html><html><head><meta name="csrf-token" content="${STALE_TOKEN}"></head><body>
  <div data-dashboard-editor>
    <form
      hx-put="/api/v1/days/2026-08-12"
      hx-target="#save-status"
      hx-swap="innerHTML"
      data-save-feedback
      data-dashboard-save-form
      data-dashboard-date="2026-08-12"
      data-today-entry-exists="true"
      data-autosave-clear-url="/api/v1/days/2026-08-12?source=dashboard"
      data-autosave-saving="Saving..."
      data-autosave-saved="Saved"
      data-autosave-invalid="Fix the form errors to save"
      data-autosave-undo="Undo"
      data-day-save-failed-text="Couldn't save."
      data-day-save-retry-label="Try again">
      <input type="hidden" name="day_form_account" value="${OWN_BINDING}">
      <textarea id="today-notes" name="notes" data-dashboard-notes>${TYPED_NOTE}</textarea>
      <div id="save-status" class="save-status" aria-live="polite"></div>
      <div class="dashboard-autosave-indicator" data-dashboard-autosave-indicator data-autosave-state="idle" aria-live="polite"></div>
    </form>
  </div>
</body></html>`;

function pageWithToken(token, extra = "") {
  return `<!doctype html><html><head><meta name="csrf-token" content="${token}"></head><body>${extra}</body></html>`;
}

function okPage(text, url = PAGE_URL) {
  return { ok: true, status: 200, url, headers: { get: () => null }, text: () => Promise.resolve(text) };
}

const flush = () => new Promise((resolve) => setTimeout(resolve, 0));

function currentToken(window) {
  return window.document.querySelector('meta[name="csrf-token"]').getAttribute("content");
}

function dayForm(window) {
  return window.document.querySelector("[data-day-editor-form]");
}

function fireResponseError(window, xhr) {
  dayForm(window).dispatchEvent(
    new window.CustomEvent("htmx:response:error", {
      detail: htmx4Detail({ elt: dayForm(window), target: window.document.getElementById("calendar-save-status"), xhr }),
      bubbles: true,
    })
  );
}

function notice(window) {
  return window.document.querySelector("#calendar-save-status [data-day-save-failed]");
}

/** Loads the page with a fetch whose every answer comes from `answer(url, init)`. */
async function load(answer, { html = PAGE, url = PAGE_URL } = {}) {
  const calls = [];
  const dom = await loadDOMWithScript(APP_BUNDLE, {
    html,
    url,
    beforeRun: (window) => {
      window.fetch = (url, init) => {
        calls.push({ url: String(url), init: init || {} });
        return answer(String(url), init || {});
      };
    },
  });
  return { dom, calls };
}

test("a 403 on a day save re-reads the token from the privacy page and keeps the entry", async () => {
  const { dom, calls } = await load(() => Promise.resolve(okPage(pageWithToken(FRESH_TOKEN), "https://ovumcy.test/privacy")));
  try {
    fireResponseError(dom.window, { status: 403, responseText: FORBIDDEN_FRAGMENT });
    await flush();

    assert.equal(calls.length, 1, "exactly one refresh per refused write");
    assert.equal(calls[0].url, "/privacy", "the fixed refresh page, not the current path, no origin of its own");
    assert.equal(calls[0].init.method, "GET");
    assert.equal(calls[0].init.credentials, "same-origin");
    assert.equal(currentToken(dom.window), FRESH_TOKEN);
    assert.equal(
      dom.window.document.querySelector('input[name="csrf_token"]').value,
      FRESH_TOKEN,
      "the hidden token input mirrors the meta"
    );

    assert.ok(notice(dom.window), "the failure notice is still rendered");
    assert.ok(notice(dom.window).querySelector("[data-day-save-retry]"), "with its Retry");
    assert.equal(dayForm(dom.window).querySelector("#calendar-notes").value, TYPED_NOTE);
  } finally {
    dom.window.close();
  }
});

// A GET of the TOTP enrolment page mints a new secret into the setup cookie
// while the page still shows the old QR code, so a refresh that re-fetched the
// page the owner is on would break the enrolment it was meant to rescue. The
// same holds for every other shown-once surface.
test("a CSRF refusal on a shown-once page never fetches that page", async () => {
  const shownOnce = [
    "/settings/2fa",
    "/recovery-code",
    "/settings/calendar-feed",
    "/auth/oidc/start",
    "/auth/oidc/callback",
    "/auth/oidc/callback/continue",
    "/auth/oidc/logout/redirect",
    "/register/welcome",
  ];
  for (const path of shownOnce) {
    const { dom, calls } = await load(() => Promise.resolve(okPage(pageWithToken(FRESH_TOKEN), "https://ovumcy.test/privacy")), {
      html: CONTROL_PAGE,
      url: `https://ovumcy.test${path}`,
    });
    try {
      refuseControl(dom.window, "cycle-start", dom.window.document.getElementById("dashboard-status"), {
        status: 403,
        responseText: FORBIDDEN_FRAGMENT,
      });
      await flush();

      assert.deepEqual(
        calls.map((call) => call.url),
        ["/privacy"],
        `${path}: the only request is the fixed refresh page`
      );
      assert.equal(currentToken(dom.window), FRESH_TOKEN, `${path}: the token is still refreshed`);
    } finally {
      dom.window.close();
    }
  }
});

test("the refresh never re-sends the write by itself", async () => {
  const { dom, calls } = await load(() => Promise.resolve(okPage(pageWithToken(FRESH_TOKEN))));
  try {
    let submissions = 0;
    dayForm(dom.window).requestSubmit = () => {
      submissions += 1;
    };
    fireResponseError(dom.window, { status: 403, responseText: FORBIDDEN_FRAGMENT });
    await flush();

    assert.equal(submissions, 0, "only the owner's Retry submits again");
    assert.deepEqual(
      calls.map((call) => call.init.method),
      ["GET"],
      "the only request is the token refresh, never a write"
    );
  } finally {
    dom.window.close();
  }
});

test("the Retry after a refresh sends the fresh token", async () => {
  const { dom } = await load(() => Promise.resolve(okPage(pageWithToken(FRESH_TOKEN))));
  try {
    fireResponseError(dom.window, { status: 403, responseText: FORBIDDEN_FRAGMENT });
    await flush();

    let submissions = 0;
    dayForm(dom.window).requestSubmit = () => {
      submissions += 1;
    };
    notice(dom.window)
      .querySelector("[data-day-save-retry]")
      .dispatchEvent(new dom.window.MouseEvent("click", { bubbles: true, cancelable: true }));
    assert.ok(submissions > 0, "Retry resubmits the form");

    const detail = htmx4Detail({ request: { method: "PUT", body: new dom.window.FormData(), headers: {} } });
    dom.window.document.body.dispatchEvent(new dom.window.CustomEvent("htmx:config:request", { detail, bubbles: true }));
    assert.equal(detail.ctx.request.headers["X-CSRF-Token"], FRESH_TOKEN);
    assert.equal(detail.ctx.request.body.get("csrf_token"), FRESH_TOKEN);
  } finally {
    dom.window.close();
  }
});

test("a Retry pressed before the refresh settles waits for it", async () => {
  let release;
  const gate = new Promise((resolve) => {
    release = resolve;
  });
  const { dom } = await load(() => gate);
  try {
    fireResponseError(dom.window, { status: 403, responseText: FORBIDDEN_FRAGMENT });
    await flush();

    let submissions = 0;
    dayForm(dom.window).requestSubmit = () => {
      submissions += 1;
    };
    notice(dom.window)
      .querySelector("[data-day-save-retry]")
      .dispatchEvent(new dom.window.MouseEvent("click", { bubbles: true, cancelable: true }));
    await flush();
    assert.equal(submissions, 0, "nothing is sent while the token is still stale");

    release(okPage(pageWithToken(FRESH_TOKEN)));
    await flush();
    assert.ok(submissions > 0, "the Retry goes out once the refresh has settled");
    assert.equal(currentToken(dom.window), FRESH_TOKEN, "and it goes out under the fresh token");
  } finally {
    dom.window.close();
  }
});

test("a second refusal while a refresh is in flight shares it", async () => {
  let release;
  const gate = new Promise((resolve) => {
    release = resolve;
  });
  const { dom, calls } = await load(() => gate);
  try {
    fireResponseError(dom.window, { status: 403, responseText: FORBIDDEN_FRAGMENT });
    fireResponseError(dom.window, { status: 403, responseText: FORBIDDEN_FRAGMENT });
    await flush();
    assert.equal(calls.length, 1);
    release(okPage(pageWithToken(FRESH_TOKEN)));
    await flush();
  } finally {
    dom.window.close();
  }
});

test("a refresh that fails changes nothing", async () => {
  const outcomes = {
    "network down": () => Promise.reject(new Error("network down")),
    "server error": () => Promise.resolve({ ...okPage(""), ok: false, status: 500 }),
    "no token in the page": () => Promise.resolve(okPage("<!doctype html><html><head></head><body>hi</body></html>")),
    "an empty token": () => Promise.resolve(okPage(pageWithToken(""))),
    "a token of the wrong shape": () => Promise.resolve(okPage(pageWithToken('x"><script>1</script>'))),
    "an off-origin answer": () =>
      Promise.resolve(okPage(pageWithToken(FRESH_TOKEN), "https://elsewhere.example/calendar")),
    "an answer that names no origin": () => Promise.resolve(okPage(pageWithToken(FRESH_TOKEN), "")),
    "an unreadable body": () => Promise.resolve({ ...okPage(""), text: () => Promise.reject(new Error("aborted")) }),
  };

  for (const [name, answer] of Object.entries(outcomes)) {
    const { dom, calls } = await load(answer);
    try {
      fireResponseError(dom.window, { status: 403, responseText: FORBIDDEN_FRAGMENT });
      await flush();

      assert.equal(calls.length, 1, `${name}: one attempt, no loop`);
      assert.equal(currentToken(dom.window), STALE_TOKEN, `${name}: the token is left as it was`);
      assert.ok(
        notice(dom.window).querySelector("[data-day-save-retry]"),
        `${name}: the Retry is still offered`
      );
      assert.equal(dayForm(dom.window).querySelector("#calendar-notes").value, TYPED_NOTE, `${name}: entry intact`);
    } finally {
      dom.window.close();
    }
  }
});

test("a 403 that is not the CSRF refusal gets its Retry and no refresh", async () => {
  const bodies = {
    "owner access required": '<div class="status-error" data-flash-key="common.error.owner_access_required">Nope.</div>',
    "the shared forbidden key": SHARED_FORBIDDEN_FRAGMENT,
    "an error block under another key": '<div class="status-error" data-flash-key="something.else">Nope.</div>',
  };

  for (const [name, responseText] of Object.entries(bodies)) {
    const { dom, calls } = await load(() => Promise.resolve(okPage(pageWithToken(FRESH_TOKEN))));
    try {
      fireResponseError(dom.window, { status: 403, responseText });
      await flush();

      assert.ok(notice(dom.window), `${name}: a failure notice is rendered`);
      assert.ok(notice(dom.window).querySelector("[data-day-save-retry]"), `${name}: with a Retry`);
      assert.equal(calls.length, 0, `${name}: a fresh token cannot fix it, so no page is fetched`);
      assert.equal(currentToken(dom.window), STALE_TOKEN, `${name}: the token is left as it was`);
    } finally {
      dom.window.close();
    }
  }
});

// A proxy's own 403 page names no key. The server was reached, so the notice
// must not say the connection is down, and the token may be the stale one.
test("a 403 whose body names no key is the CSRF refusal: token refreshed, refusal copy, Retry", async () => {
  const bodies = {
    "plain text": "Forbidden",
    "a proxy's html page": "<html><body><h1>403 Forbidden</h1><p>blocked by the gateway</p></body></html>",
    "empty body": "",
    "an error block with no key": '<div class="status-error">Nope.</div>',
    "no body at all": undefined,
  };

  for (const [name, responseText] of Object.entries(bodies)) {
    const { dom, calls } = await load(() => Promise.resolve(okPage(pageWithToken(FRESH_TOKEN))));
    try {
      fireResponseError(dom.window, { status: 403, responseText });
      await flush();

      const message = notice(dom.window).querySelector(".status-notice-message");
      assert.equal(message.textContent, REFUSED_TEXT, `${name}: the refusal copy, not the connection copy`);
      assert.doesNotMatch(message.textContent, /couldn't save/i, `${name}`);
      assert.equal(message.getAttribute("data-notice-key"), "common.error.csrf_refused", name);
      assert.ok(notice(dom.window).querySelector("[data-day-save-retry]"), `${name}: with a Retry`);
      assert.equal(calls.length, 1, `${name}: the token is refreshed anyway`);
      assert.equal(currentToken(dom.window), FRESH_TOKEN, name);
      assert.equal(dayForm(dom.window).querySelector("#calendar-notes").value, TYPED_NOTE, `${name}: entry intact`);
    } finally {
      dom.window.close();
    }
  }
});

test("a dashboard autosave refused by a keyless 403 shows the refusal copy and refreshes the token", async () => {
  const { dom, calls } = await load(
    (url, init) =>
      init.method === "GET"
        ? Promise.resolve(okPage(pageWithToken(FRESH_TOKEN)))
        : Promise.resolve({
            ok: false,
            status: 403,
            headers: { get: () => null },
            text: () => Promise.resolve("<html>403 Forbidden</html>"),
          }),
    { html: DASHBOARD_PAGE.replace('data-day-save-retry-label="Try again">', 'data-day-save-retry-label="Try again" data-day-save-refused-text="' + REFUSED_TEXT + '">') }
  );
  try {
    dom.window.document.querySelector("#today-notes").dispatchEvent(new dom.window.Event("input", { bubbles: true }));
    dom.window.dispatchEvent(new dom.window.Event("pagehide"));
    await flush();
    await flush();

    const message = dom.window.document.querySelector("#save-status [data-day-save-failed] .status-notice-message");
    assert.equal(message.textContent, REFUSED_TEXT);
    assert.deepEqual(
      calls.map((call) => call.init.method),
      ["PATCH", "GET"]
    );
    assert.equal(currentToken(dom.window), FRESH_TOKEN);
  } finally {
    dom.window.close();
  }
});

// The delete and cycle-start controls are not the day form: they show the
// server's CSRF copy (or the page's own when the answer named none), never the
// shared forbidden copy that sends the owner to reload before anything else.
// The CSRF copy leads with trying again (the token is refreshed here) and keeps
// the reload only as the fallback a form posted without JavaScript needs.
const CONTROL_PAGE = `<!doctype html><html><head><meta name="csrf-token" content="${STALE_TOKEN}"></head>
  <body data-csrf-refused="${CSRF_COPY}">
    <div id="dashboard-status" class="save-status" aria-live="polite"></div>
    <form id="cycle-start" hx-post="/api/v1/days/2026-08-12/cycle-start?source=dashboard" hx-target="#dashboard-status" data-cycle-start-confirm-form></form>
    <aside id="day-editor"><form id="delete" hx-delete="/api/v1/days/2026-08-12?source=calendar" hx-target="#day-editor" data-day-delete-form></form></aside>
  </body></html>`;

function refuseControl(window, id, target, xhr) {
  window.document.getElementById(id).dispatchEvent(
    new window.CustomEvent("htmx:response:error", {
      detail: htmx4Detail({ elt: window.document.getElementById(id), target, xhr }),
      bubbles: true,
    })
  );
}

test("the cycle-start control shows the CSRF copy beside it, from the server or from the page", async () => {
  for (const [name, responseText] of Object.entries({ "the server's fragment": FORBIDDEN_FRAGMENT, "a keyless proxy page": "<html>403</html>" })) {
    const { dom, calls } = await load(() => Promise.resolve(okPage(pageWithToken(FRESH_TOKEN))), { html: CONTROL_PAGE });
    try {
      refuseControl(dom.window, "cycle-start", dom.window.document.getElementById("dashboard-status"), { status: 403, responseText });
      await flush();

      const shown = dom.window.document.querySelector("#dashboard-status .status-error");
      assert.equal(shown.textContent, CSRF_COPY, name);
      assert.notEqual(shown.textContent, SHARED_FORBIDDEN_COPY, name);
      assert.match(shown.textContent, /^That action was refused\. Please try again;/, `${name}: trying again comes first`);
      assert.equal(calls.length, 1, `${name}: the token is refreshed so the retry can land`);
      assert.equal(currentToken(dom.window), FRESH_TOKEN, name);
    } finally {
      dom.window.close();
    }
  }
});

test("the calendar editor's delete control, which has no status area, still says so", async () => {
  const { dom, calls } = await load(() => Promise.resolve(okPage(pageWithToken(FRESH_TOKEN))), { html: CONTROL_PAGE });
  try {
    const editor = dom.window.document.getElementById("day-editor");
    refuseControl(dom.window, "delete", editor, { status: 403, responseText: FORBIDDEN_FRAGMENT });
    await flush();

    const toast = dom.window.document.querySelector(".toast-stack .toast-message");
    assert.ok(toast, "the refusal is announced through the toast stack");
    assert.equal(toast.textContent, CSRF_COPY);
    assert.ok(editor.querySelector("#delete"), "the editor is left as it was");
    assert.equal(calls.length, 1);
    assert.equal(currentToken(dom.window), FRESH_TOKEN);

    // A refusal that is not the CSRF one keeps the old behaviour: no toast.
    dom.window.document.querySelector(".toast-stack").replaceChildren();
    refuseControl(dom.window, "delete", editor, { status: 403, responseText: SHARED_FORBIDDEN_FRAGMENT });
    await flush();
    assert.equal(dom.window.document.querySelector(".toast-stack .toast-message"), null);
    assert.equal(calls.length, 1, "and no further refresh");
  } finally {
    dom.window.close();
  }
});

test("an error answer is parsed once, whichever branch shows it", async () => {
  const { dom } = await load(() => Promise.resolve(okPage(pageWithToken(FRESH_TOKEN))), { html: CONTROL_PAGE });
  try {
    // The harness delivers DOMContentLoaded once, so the handler is registered
    // once: one refusal is one run of it (each run toasts a CSRF refusal that has
    // no status area), and one run must parse the answer exactly once.
    refuseControl(dom.window, "delete", dom.window.document.getElementById("day-editor"), {
      status: 403,
      responseText: FORBIDDEN_FRAGMENT,
    });
    assert.equal(dom.window.document.querySelectorAll(".toast-stack .toast-message").length, 1, "the handler runs once per refusal");

    const prototype = dom.window.DOMParser.prototype;
    const original = prototype.parseFromString;
    let parses = 0;
    prototype.parseFromString = function (...args) {
      parses += 1;
      return original.apply(this, args);
    };
    try {
      refuseControl(dom.window, "cycle-start", dom.window.document.getElementById("dashboard-status"), {
        status: 422,
        responseText: '<div class="status-error" data-flash-key="error.invalid_payload">Check the form.</div>',
      });
    } finally {
      prototype.parseFromString = original;
    }
    assert.equal(dom.window.document.querySelector("#dashboard-status .status-error").textContent, "Check the form.");
    assert.equal(parses, 1, "one parse per run of the handler, not one per branch that reads the answer");
  } finally {
    dom.window.close();
  }
});

test("the CSRF refusal is worded for the Retry beside it, not for a reload", async () => {
  const { dom } = await load(() => Promise.resolve(okPage(pageWithToken(FRESH_TOKEN))));
  try {
    fireResponseError(dom.window, { status: 403, responseText: FORBIDDEN_FRAGMENT });
    await flush();

    const message = notice(dom.window).querySelector(".status-notice-message");
    assert.equal(message.textContent, REFUSED_TEXT);
    assert.doesNotMatch(message.textContent, /reload/i);
    assert.ok(notice(dom.window).querySelector("[data-day-save-retry]"));
  } finally {
    dom.window.close();
  }
});

test("only a 403 triggers a refresh", async () => {
  for (const status of [0, 400, 401, 409, 422, 429, 500, 503]) {
    const { dom, calls } = await load(() => Promise.resolve(okPage(pageWithToken(FRESH_TOKEN))));
    try {
      fireResponseError(dom.window, { status, responseText: FORBIDDEN_FRAGMENT });
      await flush();
      assert.equal(calls.length, 0, `status ${status} must not fetch`);
      assert.equal(currentToken(dom.window), STALE_TOKEN);
    } finally {
      dom.window.close();
    }
  }
});

test("a CSRF 403 on any htmx control refreshes the token, and another 403 does not", async () => {
  const { dom, calls } = await load(() => Promise.resolve(okPage(pageWithToken(FRESH_TOKEN))));
  try {
    const other = dom.window.document.createElement("button");
    dom.window.document.body.appendChild(other);
    const fire = (requestPath, responseText) =>
      other.dispatchEvent(
        new dom.window.CustomEvent("htmx:response:error", {
          detail: htmx4Detail({ elt: other, target: other, xhr: { status: 403, responseText } }),
          bubbles: true,
        })
      );

    fire("/api/v1/sessions/current", SHARED_FORBIDDEN_FRAGMENT);
    await flush();
    assert.equal(calls.length, 0, "a refusal under the shared forbidden key is not a stale token");

    // Every surface that shows the CSRF copy tells the owner to try again, so
    // every one of them re-reads the token: a settings form is no exception.
    fire("/api/v1/users/current/profile", FORBIDDEN_FRAGMENT);
    await flush();
    assert.equal(calls.length, 1);
    assert.equal(currentToken(dom.window), FRESH_TOKEN);
  } finally {
    dom.window.close();
  }
});

test("only the token is adopted: nothing else in the fetched page enters this one", async () => {
  const hostile = pageWithToken(
    FRESH_TOKEN,
    `<input type="hidden" name="day_form_account" value="binding-of-another-account">
     <script>window.__refreshXSSFired = true</script>
     <div id="injected">from the fetched page</div>`
  );
  const { dom } = await load(() => Promise.resolve(okPage(hostile)));
  try {
    fireResponseError(dom.window, { status: 403, responseText: FORBIDDEN_FRAGMENT });
    await flush();

    assert.equal(currentToken(dom.window), FRESH_TOKEN);
    assert.equal(
      dom.window.document.querySelector('input[name="day_form_account"]').value,
      OWN_BINDING,
      "the account binding is never refreshed: a write after another account signed in must still be refused"
    );
    assert.equal(dom.window.document.getElementById("injected"), null);
    assert.equal(dom.window.__refreshXSSFired, undefined);
  } finally {
    dom.window.close();
  }
});

test("a refused dashboard autosave refreshes the token, then Retry sends it", async () => {
  let writes = 0;
  const { dom, calls } = await load(
    (url, init) => {
      if (init.method === "GET") {
        return Promise.resolve(okPage(pageWithToken(FRESH_TOKEN)));
      }
      writes += 1;
      if (writes === 1) {
        return Promise.resolve({
          ok: false,
          status: 403,
          headers: { get: () => null },
          text: () => Promise.resolve(FORBIDDEN_FRAGMENT),
        });
      }
      return Promise.resolve({ ok: true, status: 200, headers: { get: () => null }, text: () => Promise.resolve("") });
    },
    { html: DASHBOARD_PAGE }
  );
  try {
    const notes = dom.window.document.querySelector("#today-notes");
    notes.dispatchEvent(new dom.window.Event("input", { bubbles: true }));
    dom.window.dispatchEvent(new dom.window.Event("pagehide"));
    await flush();
    await flush();

    assert.deepEqual(
      calls.map((call) => call.init.method),
      ["PATCH", "GET"],
      "one refused write, then one token refresh, and no automatic re-send"
    );
    assert.equal(calls[0].init.headers["X-CSRF-Token"], STALE_TOKEN);
    assert.equal(currentToken(dom.window), FRESH_TOKEN);

    const retry = dom.window.document.querySelector("#save-status [data-day-save-retry]");
    assert.ok(retry, "the dashboard notice offers its Retry");
    retry.dispatchEvent(new dom.window.MouseEvent("click", { bubbles: true, cancelable: true }));
    await flush();

    assert.equal(calls.length, 3);
    assert.equal(calls[2].init.method, "PATCH");
    assert.equal(calls[2].init.headers["X-CSRF-Token"], FRESH_TOKEN, "the retry carries the refreshed token");
    assert.equal(
      calls[2].init.headers["X-Ovumcy-Day-Form-Account"],
      OWN_BINDING,
      "and still the binding of the account that rendered the page"
    );
    assert.equal(notes.value, TYPED_NOTE);
  } finally {
    dom.window.close();
  }
});

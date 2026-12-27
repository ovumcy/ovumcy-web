// The dashboard journal has no save button: the page saves itself. That makes
// two properties load-bearing, and neither is observable from the markup alone.
//
// The safety rail first: a day nobody touched must produce NO request. The
// dashboard renders every control the owner tracks, most of them empty, and a
// save fired on page load would write those defaults back as observations
// about the day — "not a period day, no symptoms, mood unset" recorded as if
// the owner had said so. Only a control the owner actually changed may make the
// form dirty, and only a dirty form is ever sent.
//
// Then undo: one step back, held in memory on the form node and nowhere else.
// A day entry is health data — the snapshot is never written to localStorage,
// sessionStorage, or any other client store.

import test from "node:test";
import assert from "node:assert/strict";
import { readAppBundle, loadDOMWithScript, htmx4Detail } from "./_helpers.mjs";

const APP_BUNDLE = readAppBundle();

const TODAY = "2026-08-12";
const SAVED_LABEL = "Saved";
const UNDO_LABEL = "Undo";
// The account binding the page renders; the server refuses a day write from a
// rendered page that does not carry it, the body-less undo DELETE included.
const ACCOUNT_BINDING = "unit-test-account-binding";
const ACCOUNT_HEADER = "X-Ovumcy-Day-Form-Account";

function dashboardPage({ entryExists = false, notes = "", periodFromStoredStart = false } = {}) {
  const storedStartMarker = periodFromStoredStart
    ? `<input type="hidden" name="period_from_stored_start" value="true">`
    : "";
  return `<!doctype html><html><head><meta name="csrf-token" content="unit-test-token"></head><body>
  <div data-dashboard-editor>
    <form
      hx-put="/api/v1/days/${TODAY}"
      hx-target="#save-status"
      hx-swap="innerHTML"
      data-save-feedback
      data-dashboard-save-form
      data-dashboard-date="${TODAY}"
      data-today-entry-exists="${entryExists ? "true" : "false"}"
      data-today-period-from-stored-start="${periodFromStoredStart ? "true" : "false"}"
      data-autosave-clear-url="/api/v1/days/${TODAY}?source=dashboard"
      data-autosave-saving="Saving..."
      data-autosave-saved="${SAVED_LABEL}"
      data-autosave-invalid="Fix the form errors to save"
      data-autosave-undo="${UNDO_LABEL}"
      data-day-save-failed-text="Couldn't save. Your entry is still here."
      data-day-save-retry-label="Try again">
      <input type="hidden" name="csrf_token" value="unit-test-token">
      ${storedStartMarker}
      <input type="hidden" name="day_form_account" value="${ACCOUNT_BINDING}">
      <label class="period-toggle" data-binary-toggle data-active="${periodFromStoredStart ? "true" : "false"}">
        <input type="checkbox" name="is_period" value="true" data-period-toggle data-binary-toggle-input${periodFromStoredStart ? " checked" : ""}>
      </label>
      <input type="radio" name="mood" value="4">
      <input type="checkbox" name="symptom_ids" value="7">
      <textarea id="today-notes" name="notes" data-dashboard-notes>${notes}</textarea>
      <div id="save-status" class="save-status" aria-live="polite"></div>
      <div class="dashboard-autosave-indicator" data-dashboard-autosave-indicator data-autosave-state="idle" aria-live="polite"></div>
    </form>
  </div>
</body></html>`;
}

/**
 * Records every fetch and leaves each one unresolved until `settleAll` is
 * called, so a test can hold a save open on the wire without a timer.
 */
function installDeferredFetchRecorder(window) {
  const calls = [];
  const pending = [];
  window.fetch = (url, init) => {
    calls.push({ url: String(url), init: init || {} });
    return new Promise((resolve) => {
      pending.push(() =>
        resolve({
          ok: true,
          status: 200,
          headers: { get: () => null },
          text: () => Promise.resolve(""),
        })
      );
    });
  };
  return {
    calls,
    settleAll() {
      const waiting = pending.splice(0, pending.length);
      waiting.forEach((resolve) => resolve());
    },
  };
}

/** Records every fetch the bundle makes and answers each one with `ok`. */
function installFetchRecorder(window, { ok = true } = {}) {
  const calls = [];
  window.fetch = (url, init) => {
    calls.push({ url: String(url), init: init || {} });
    return Promise.resolve({
      ok,
      status: ok ? 200 : 500,
      headers: { get: () => null },
      text: () => Promise.resolve(""),
    });
  };
  return calls;
}

async function loadDashboard(options = {}) {
  let calls = [];
  const dom = await loadDOMWithScript(APP_BUNDLE, {
    html: dashboardPage(options),
    beforeRun: (window) => {
      calls = installFetchRecorder(window, options);
    },
  });
  return { dom, calls: () => calls };
}

function form(window) {
  return window.document.querySelector("[data-dashboard-save-form]");
}

function indicator(window) {
  return window.document.querySelector("[data-dashboard-autosave-indicator]");
}

function undoButton(window) {
  return window.document.querySelector("[data-dashboard-autosave-undo]");
}

function fireChange(node) {
  node.dispatchEvent(new node.ownerDocument.defaultView.Event("change", { bubbles: true }));
}

// The keepalive flush the bundle runs when the page is really going away
// (`pagehide`) reaches the same runner the 2 s debounce does, so a test can get
// at the request without sitting out the debounce. What it cannot do is invent
// a request the runner would not make: an untouched form is still skipped,
// which is exactly the rail below. With a save already open it takes the other
// branch and sends the newest body itself — the subject of the in-flight test
// further down.
function flushAutosave(window) {
  window.dispatchEvent(new window.Event("pagehide"));
}

function settle() {
  return new Promise((resolve) => setTimeout(resolve, 0));
}

function bodyOf(call) {
  return String(call.init.body || "");
}

// The runner serializes with URLSearchParams, so a space is "+", not "%20".
function formValue(name, value) {
  return new URLSearchParams([[name, value]]).toString();
}

test("an untouched dashboard sends nothing, even once the debounce window has passed", async () => {
  const { dom, calls } = await loadDashboard();
  try {
    // Real time, not a stubbed clock: the debounce is 2 s, so an autosave armed
    // at page load would have fired well inside this window.
    await new Promise((resolve) => setTimeout(resolve, 2400));
    flushAutosave(dom.window);
    await settle();

    assert.deepEqual(
      calls().map((call) => call.url),
      [],
      "a dashboard nobody touched must not write the day's default values back as observations"
    );
    assert.equal(form(dom.window).dataset.autosaveDirty, undefined);
    assert.equal(indicator(dom.window).getAttribute("data-autosave-state"), "idle");
    assert.equal(indicator(dom.window).textContent, "", "idle says nothing at all");
  } finally {
    dom.window.close();
  }
});

test("one changed control saves, and carries no value for the controls left alone", async () => {
  const { dom, calls } = await loadDashboard();
  try {
    const mood = dom.window.document.querySelector("input[name='mood'][value='4']");
    mood.checked = true;
    fireChange(mood);
    flushAutosave(dom.window);
    await settle();

    assert.equal(calls().length, 1, "one touched control, one save");
    const call = calls()[0];
    assert.equal(call.url, `/api/v1/days/${TODAY}`);
    assert.equal(call.init.method, "PATCH", "the autosave states only what changed");

    const body = bodyOf(call);
    assert.ok(body.includes("mood=4"), "the control the owner touched travels");
    assert.equal(
      body.includes("is_period"),
      false,
      "an untouched period toggle must not be recorded as an answer about the day"
    );
    assert.equal(body.includes("symptom_ids"), false, "no untouched symptom is recorded");
  } finally {
    dom.window.close();
  }
});

test("a saved day offers one step back, and taking it restores what the server held", async () => {
  const { dom, calls } = await loadDashboard({ entryExists: true, notes: "slept well" });
  try {
    const notes = dom.window.document.querySelector("#today-notes");
    notes.value = "slept badly";
    notes.dispatchEvent(new dom.window.Event("input", { bubbles: true }));
    flushAutosave(dom.window);
    await settle();

    assert.equal(calls().length, 1);
    assert.ok(bodyOf(calls()[0]).includes(formValue("notes", "slept badly")));

    assert.equal(indicator(dom.window).getAttribute("data-autosave-state"), "saved");
    assert.ok(
      indicator(dom.window).textContent.includes(SAVED_LABEL),
      "the saved state names itself"
    );

    const undo = undoButton(dom.window);
    assert.ok(undo, "a completed save offers the step back");
    assert.equal(undo.type, "button", "the undo must not submit the form it sits in");
    assert.equal(undo.textContent, UNDO_LABEL, "the control carries its own accessible name");
    assert.equal(undo.querySelectorAll("[aria-hidden='true']").length, 0);

    undo.dispatchEvent(new dom.window.MouseEvent("click", { bubbles: true, cancelable: true }));
    await settle();

    assert.equal(calls().length, 2, "the undo saves through the same path");
    const undoBody = new URLSearchParams(bodyOf(calls()[1]));
    assert.deepEqual(
      undoBody.getAll("notes"),
      ["slept well"],
      "the undo sends the state the server held before the save, and only that"
    );
    assert.deepEqual(
      undoBody.getAll("base_notes"),
      ["slept badly"],
      "the undone value travels only as the base the undo replaces"
    );
    assert.equal(notes.value, "slept well", "and from the screen");

    // Depth one: undoing an undo is not on offer.
    assert.equal(undoButton(dom.window), null);
  } finally {
    dom.window.close();
  }
});

test("undoing the first save of an empty day clears it instead of writing an empty entry", async () => {
  const { dom, calls } = await loadDashboard({ entryExists: false });
  try {
    const toggle = dom.window.document.querySelector("input[name='is_period']");
    toggle.checked = true;
    fireChange(toggle);
    flushAutosave(dom.window);
    await settle();

    assert.equal(calls().length, 1);
    undoButton(dom.window).dispatchEvent(
      new dom.window.MouseEvent("click", { bubbles: true, cancelable: true })
    );
    await settle();

    assert.equal(calls().length, 2);
    assert.equal(calls()[1].init.method, "DELETE", "an empty day is an absent entry, not an empty one");
    assert.equal(calls()[1].url, `/api/v1/days/${TODAY}?source=dashboard`);
    assert.deepEqual(
      [...new URLSearchParams(calls()[1].init.body).keys()],
      ["save_order"],
      "the undo DELETE carries nothing of the day, only its own name"
    );
    assert.equal(
      calls()[1].init.headers[ACCOUNT_HEADER],
      ACCOUNT_BINDING,
      "the undo must name the account the page was rendered for in a header"
    );
    assert.equal(calls()[0].init.headers[ACCOUNT_HEADER], ACCOUNT_BINDING, "the save carries the same binding");
    assert.equal(toggle.checked, false, "the screen goes back with it");
  } finally {
    dom.window.close();
  }
});

// A day with no saved entry whose period is ticked from the stored onboarding
// start is not an empty day. Undoing the first save back to it must not DELETE
// the day — a delete withdraws the stored start — and it names only the undone
// field: the server reads the row-less start as ticked, so the tick it never
// names stays.
test("undoing the first save of a day ticked from the stored start keeps the tick instead of clearing the day", async () => {
  const { dom, calls } = await loadDashboard({ entryExists: false, periodFromStoredStart: true });
  try {
    const mood = dom.window.document.querySelector("input[name='mood'][value='4']");
    mood.checked = true;
    fireChange(mood);
    flushAutosave(dom.window);
    await settle();

    assert.equal(calls().length, 1);
    undoButton(dom.window).dispatchEvent(
      new dom.window.MouseEvent("click", { bubbles: true, cancelable: true })
    );
    await settle();

    assert.equal(calls().length, 2, "the undo goes out");
    assert.equal(
      calls()[1].init.method,
      "PATCH",
      "a day ticked from the stored start is not cleared by an undo"
    );
    assert.equal(calls()[1].url, `/api/v1/days/${TODAY}`);
    const undoBody = bodyOf(calls()[1]);
    assert.equal(undoBody.includes(formValue("is_period", "false")), false, "the undo never un-ticks the start");
    assert.equal(new URLSearchParams(undoBody).get("mood"), "", "the undone mood is cleared by name");
    assert.equal(mood.checked, false, "and from the screen");
  } finally {
    dom.window.close();
  }
});

// The journal has no save button, so the page leaving is the last chance the
// newest value gets. An edit made while an earlier save is still open bumps the
// version but queues nothing — the only thing that would ever carry it is the
// re-arm that runs after the response, a timer no unload survives. So the
// unload flush has to put that body on the wire itself.
test("an edit made while a save is in flight still reaches the server on unload", async () => {
  const recorder = { value: null };
  const dom = await loadDOMWithScript(APP_BUNDLE, {
    html: dashboardPage({ entryExists: true, notes: "" }),
    beforeRun: (window) => {
      recorder.value = installDeferredFetchRecorder(window);
    },
  });
  const { calls, settleAll } = recorder.value;
  try {
    const notes = dom.window.document.querySelector("#today-notes");
    notes.value = "first edit";
    notes.dispatchEvent(new dom.window.Event("input", { bubbles: true }));
    flushAutosave(dom.window);
    await settle();

    assert.equal(calls.length, 1, "the first edit goes out");
    assert.ok(bodyOf(calls[0]).includes(formValue("notes", "first edit")));

    // The response never arrives: this save is still open on the wire.
    notes.value = "newer edit before navigation";
    notes.dispatchEvent(new dom.window.Event("input", { bubbles: true }));
    flushAutosave(dom.window);
    await settle();

    assert.equal(calls.length, 2, "the edit made during the open save is sent on its own request");
    const flushed = calls[1];
    assert.equal(flushed.url, `/api/v1/days/${TODAY}`);
    assert.equal(flushed.init.method, "PATCH");
    const flushedBody = new URLSearchParams(bodyOf(flushed));
    assert.deepEqual(
      flushedBody.getAll("base_notes"),
      new URLSearchParams(bodyOf(calls[0])).getAll("base_notes"),
      "the page has seen no value but the one the open save is based on"
    );
    assert.equal(flushed.init.keepalive, true, "an unload request must outlive the page");
    assert.equal(flushed.init.headers[ACCOUNT_HEADER], ACCOUNT_BINDING, "the unload flush names the account the page was rendered for");
    assert.ok(
      bodyOf(flushed).includes(formValue("notes", "newer edit before navigation")),
      "the newest journal value is what the server must end up holding"
    );

    // A page restored from the back/forward cache fires pagehide again on its
    // next leave; the same body must not be sent a second time.
    flushAutosave(dom.window);
    await settle();
    assert.equal(calls.length, 2, "the unload flush sends a given version at most once");

    settleAll();
    await settle();
  } finally {
    dom.window.close();
  }
});

// The journal form carries hx-put, so an htmx submit can be open on the wire
// while the owner keeps typing. Two writers at unload — the htmx body re-sent
// beside the newer form body — are two unordered PUTs, and the older one can
// land last. One request goes out, and it carries what the form holds now.
test("an htmx save still open with a newer edit behind it leaves as one request carrying the edit", async () => {
  const recorder = { value: null };
  const dom = await loadDOMWithScript(APP_BUNDLE, {
    html: dashboardPage({ entryExists: true, notes: "" }),
    beforeRun: (window) => {
      recorder.value = installDeferredFetchRecorder(window);
    },
  });
  const { calls } = recorder.value;
  try {
    const journal = form(dom.window);
    const notes = dom.window.document.querySelector("#today-notes");
    notes.value = "what the htmx save carries";
    notes.dispatchEvent(new dom.window.Event("input", { bubbles: true }));
    journal.dispatchEvent(
      new dom.window.CustomEvent("htmx:before:request", {
        bubbles: true,
        detail: htmx4Detail({
          elt: journal,
          request: {
            method: "PUT",
            action: `/api/v1/days/${TODAY}`,
            headers: { "HX-Request": "true", "X-CSRF-Token": "unit-test-token" },
            body: new dom.window.FormData(journal),
          },
        }),
      })
    );

    notes.value = "newer edit typed while it was open";
    notes.dispatchEvent(new dom.window.Event("input", { bubbles: true }));

    const leaving = new dom.window.Event("beforeunload", { cancelable: true });
    dom.window.dispatchEvent(leaving);
    dom.window.dispatchEvent(new dom.window.Event("pagehide"));
    await settle();

    const puts = calls.filter((call) => call.init.method === "PATCH");
    assert.equal(puts.length, 1, "exactly one unload writer per form: two unordered PUTs let the older land last");
    assert.equal(puts[0].url, `/api/v1/days/${TODAY}`);
    assert.equal(puts[0].init.keepalive, true);
    assert.equal(puts[0].init.headers[ACCOUNT_HEADER], ACCOUNT_BINDING, "the unload writer names the account the page was rendered for");
    assert.ok(
      bodyOf(puts[0]).includes(formValue("notes", "newer edit typed while it was open")),
      "the journal autosaves, so the newest value typed is the one owed"
    );
    assert.equal(leaving.defaultPrevented, true, "leaving while the htmx save is open asks first");
  } finally {
    dom.window.close();
  }
});

// The save the debounce opens is the one the owner watched start ("Saving…").
// A reload or a closed tab while it is still on the wire must not cancel it:
// the request itself is a keepalive one, and the page asks before leaving.
test("a save the debounce put on the wire outlives the page, and leaving asks first", async () => {
  const recorder = { value: null };
  const dom = await loadDOMWithScript(APP_BUNDLE, {
    html: dashboardPage({ entryExists: true, notes: "" }),
    beforeRun: (window) => {
      recorder.value = installDeferredFetchRecorder(window);
    },
  });
  const { calls, settleAll } = recorder.value;
  try {
    const notes = dom.window.document.querySelector("#today-notes");
    notes.value = "edit the debounce sends";
    notes.dispatchEvent(new dom.window.Event("input", { bubbles: true }));
    await new Promise((resolve) => setTimeout(resolve, 2200));

    assert.equal(calls.length, 1, "the debounce sends the edit");
    assert.equal(calls[0].init.keepalive, true, "the ordinary autosave must outlive the page");
    assert.ok(bodyOf(calls[0]).includes(formValue("notes", "edit the debounce sends")));

    const leaving = new dom.window.Event("beforeunload", { cancelable: true });
    dom.window.dispatchEvent(leaving);
    await settle();
    assert.equal(leaving.defaultPrevented, true, "leaving while a save is open asks first");
    assert.equal(calls.length, 1, "the open keepalive request already carries the edit");

    settleAll();
    await settle();

    const settled = new dom.window.Event("beforeunload", { cancelable: true });
    dom.window.dispatchEvent(settled);
    assert.equal(settled.defaultPrevented, false, "a page with no save open leaves without a prompt");
  } finally {
    dom.window.close();
  }
});

test("the undo snapshot lives in memory only — never in client storage", async () => {
  // The hard boundary, restated for the dashboard: a day entry is health data,
  // and nothing about it may outlive the page in a client store.
  const note = "cramps since the afternoon";
  const { dom } = await loadDashboard({ entryExists: true, notes: note });
  try {
    const notes = dom.window.document.querySelector("#today-notes");
    notes.value = "quiet day";
    notes.dispatchEvent(new dom.window.Event("input", { bubbles: true }));
    flushAutosave(dom.window);
    await settle();

    assert.ok(undoButton(dom.window), "the snapshot exists");
    for (const storage of [dom.window.localStorage, dom.window.sessionStorage]) {
      for (let index = 0; index < storage.length; index += 1) {
        const key = storage.key(index);
        const value = String(storage.getItem(key));
        assert.equal(
          value.includes(note) || value.includes("quiet day"),
          false,
          `no day-entry text may be persisted client-side (found under "${key}")`
        );
      }
    }
  } finally {
    dom.window.close();
  }
});

// The open save writes what the owner has since put back: the unload body has
// to name it, or the day keeps the value that was taken away. Its base and
// shown_day stay the page's own: the server knows what the open save left.
test("a field put back while its save is open is still named on unload", async () => {
  const recorder = { value: null };
  const dom = await loadDOMWithScript(APP_BUNDLE, {
    html: dashboardPage({ entryExists: true }).replace(
      `<textarea id="today-notes"`,
      `<input type="hidden" name="shown_day" value="c.p.d"><textarea id="today-notes"`
    ),
    beforeRun: (window) => {
      recorder.value = installDeferredFetchRecorder(window);
    },
  });
  const { calls, settleAll } = recorder.value;
  try {
    const period = dom.window.document.querySelector('input[name="is_period"]');
    const symptom = dom.window.document.querySelector('input[name="symptom_ids"]');
    period.checked = true;
    symptom.checked = true;
    fireChange(period);
    fireChange(symptom);
    flushAutosave(dom.window);
    await settle();
    assert.equal(calls.length, 1, "the ticks go out");
    const open = new URLSearchParams(bodyOf(calls[0]));
    assert.equal(open.get("shown_day"), "c.p.d", "the ordinary save says what the page showed");

    period.checked = false;
    symptom.checked = false;
    fireChange(period);
    fireChange(symptom);
    flushAutosave(dom.window);
    await settle();

    assert.equal(calls.length, 2, "the un-tick leaves on its own request");
    const flushed = new URLSearchParams(bodyOf(calls[1]));
    assert.equal(flushed.get("is_period"), "false");
    assert.equal(flushed.get("symptom_ids"), "");
    assert.equal(flushed.get("base_is_period"), "false");
    assert.equal(flushed.get("base_symptom_ids"), "");
    assert.equal(flushed.get("shown_day"), "c.p.d");
    assert.equal(flushed.has("notes"), false, "a field neither save touched is not named");

    settleAll();
    await settle();
  } finally {
    dom.window.close();
  }
});

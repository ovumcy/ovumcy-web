// The page that answers a conflict and the day read again need not offer the same
// fields: Settings hid or showed one since, or a symptom was added. What the open
// form cannot hold must never read as cleared by its owner.

import test from "node:test";
import assert from "node:assert/strict";
import { readAppBundle, loadDOMWithScript } from "./_helpers.mjs";

const APP_BUNDLE = readAppBundle();
const TODAY = "2026-08-12";
const CONFLICT = '<div class="status-error" data-flash-key="daylog.save_conflict" data-flash-status="error">changed</div>';

const FIELDS = {
  mood: (value) =>
    ["3", "4", "5"].map((mood) => `<input type="radio" name="mood" value="${mood}" ${mood === value ? "checked" : ""}>`).join(""),
  notes: (value) => `<textarea name="notes" data-dashboard-notes>${value}</textarea>`,
  lh_test: (value) =>
    ["none", "positive"].map((test) => `<input type="radio" name="lh_test" value="${test}" ${test === value ? "checked" : ""}>`).join(""),
  // A name after the tick says that the symptom is shown under another one.
  symptom_ids: (value) =>
    Object.entries(value)
      .map(([id, option]) => {
        const [ticked, name] = [option].flat();
        return `<label class="choice-option"><input type="hidden" name="shown_symptom" value="${id}.${name || "name"}">
        <input type="checkbox" name="symptom_ids" value="${id}" ${ticked ? "checked" : ""}></label>`;
      })
      .join(""),
  cycle_factor_keys: (value) =>
    Object.entries(value)
      .map(
        ([key, ticked]) => `<label class="choice-option">
        <input type="checkbox" name="cycle_factor_keys" value="${key}" ${ticked ? "checked" : ""}></label>`,
      )
      .join(""),
};

function dayPage(kind, shown, fields) {
  const inner = `<input type="hidden" name="csrf_token" value="t">
    <input type="hidden" name="day_form_account" value="a">
    <input type="hidden" name="shown_day" value="${shown}">
    ${Object.entries(fields).map(([name, value]) => FIELDS[name](value)).join("")}
    <button type="submit" data-save-button>Save</button>
    <div class="save-status" aria-live="polite"></div>`;
  const attributes = `hx-put="/api/v1/days/${TODAY}" data-save-feedback data-day-conflict-refresh-url="/fresh"`;
  const form =
    kind === "dashboard"
      ? `<div data-dashboard-editor><form ${attributes} data-dashboard-save-form data-dashboard-date="${TODAY}" data-today-entry-exists="true">
        ${inner}<div data-dashboard-autosave-indicator data-autosave-state="idle"></div></form></div>`
      : `<form ${attributes} data-day-editor-form data-day-editor-date="${TODAY}">${inner}</form>`;
  return `<!doctype html><html><head><meta name="csrf-token" content="t"></head><body>${form}</body></html>`;
}

async function settle() {
  for (let turn = 0; turn < 6; turn += 1) {
    await new Promise((resolve) => setTimeout(resolve, 0));
  }
}

async function load({ kind = "dashboard", opened, fresh, answers = [] }) {
  const patches = [];
  const dom = await loadDOMWithScript(APP_BUNDLE, {
    html: dayPage(kind, "a.b.c.d", opened),
    beforeRun: (window) => {
      window.fetch = (_url, init = {}) => {
        let answer = { status: 200, text: dayPage(kind, "e.f.g.h", fresh) };
        if ((init.method || "GET") !== "GET") {
          patches.push(new URLSearchParams(String(init.body)));
          answer = answers.shift() || { status: 200, text: "" };
        }
        if (answer === "lost") {
          return new Promise(() => {});
        }
        return Promise.resolve({
          ok: answer.status < 300,
          status: answer.status,
          headers: { get: () => null },
          text: () => Promise.resolve(answer.text),
        });
      };
    },
  });
  const { window } = dom;
  const form = window.document.querySelector("form");
  // The calendar's own save goes through htmx, which is not loaded here.
  const submits = [];
  window.addEventListener("submit", (event) => {
    event.preventDefault();
    event.stopImmediatePropagation();
    submits.push(event.target);
  }, true);
  const field = (name, value) => form.querySelector(value === undefined ? `[name="${name}"]` : `[name="${name}"][value="${value}"]`);
  return {
    dom,
    window,
    form,
    patches,
    submits,
    field,
    // What a save of the form as it stands would send.
    owed() {
      const detail = {
        ctx: {
          sourceElement: form,
          target: form,
          request: { method: "PUT", action: `/api/v1/days/${TODAY}`, headers: {}, body: new window.FormData(form) },
        },
      };
      form.dispatchEvent(new window.CustomEvent("htmx:config:request", { bubbles: true, detail }));
      return new URLSearchParams([...detail.ctx.request.body.entries()]);
    },
    choose(name, value) {
      field(name, value).checked = true;
      field(name, value).dispatchEvent(new window.Event("change", { bubbles: true }));
    },
    type(value) {
      field("notes").value = value;
      field("notes").dispatchEvent(new window.Event("input", { bubbles: true }));
    },
    async leave() {
      window.dispatchEvent(new window.Event("pagehide"));
      await settle();
    },
    async resolve(choice) {
      await window.__ovumcyResolveDaySaveConflict(form, choice);
      await settle();
    },
  };
}

const DAY_KEYS = ["mood", "notes", "lh_test", "symptom_ids", "cycle_factor_keys"];

function stated(patch) {
  return DAY_KEYS.filter((key) => patch.has(key));
}

for (const kind of ["dashboard", "calendar"]) {
  for (const choice of ["mine", "theirs"]) {
    test(`${kind}, "${choice}": a field shown again since the page was opened keeps its value`, async () => {
      const page = await load({
        kind,
        opened: { mood: "3" },
        fresh: { mood: "5", notes: "stored note", lh_test: "positive" },
      });
      try {
        page.choose("mood", "4");
        await page.resolve(choice);

        assert.equal(page.field("notes").value, "stored note", "the page shows what is stored");
        assert.equal(page.field("lh_test", "positive").checked, true);
        assert.equal(page.field("mood", choice === "mine" ? "4" : "5").checked, true);
        assert.equal(page.field("shown_day").value, "e.f.g.h");
        for (const patch of page.patches) {
          assert.deepEqual(stated(patch), ["mood"], String(patch));
        }
        assert.equal(page.patches.length, kind === "dashboard" && choice === "mine" ? 1 : 0);
        assert.equal(page.submits.length, kind === "calendar" && choice === "mine" ? 1 : 0);
        // Nothing the owner did not change is owed later either.
        page.choose("mood", "3");
        assert.deepEqual(stated(page.owed()), ["mood"]);
      } finally {
        page.dom.window.close();
      }
    });
  }
}

test("a symptom added since the page was opened stays ticked", async () => {
  const page = await load({
    opened: { mood: "3", symptom_ids: { 1: false } },
    fresh: { mood: "5", symptom_ids: { 1: false, 2: true } },
  });
  try {
    page.choose("mood", "4");
    await page.resolve("mine");

    assert.equal(page.field("symptom_ids", "2").checked, true);
    assert.deepEqual(page.patches.map(stated), [["mood"]]);
  } finally {
    page.dom.window.close();
  }
});

// Each option of a list is a record of its own: the list differing on both sides
// says nothing about the options the owner did not touch.
const LISTS = {
  symptom_ids: { mine: "1", took: "2", other: "3", added: "4" },
  cycle_factor_keys: { mine: "stress", took: "illness", other: "travel", added: "new_factor" },
};

for (const kind of ["dashboard", "calendar"]) {
  for (const [name, option] of Object.entries(LISTS)) {
    for (const choice of ["mine", "theirs"]) {
      test(`${kind}, ${name}, "${choice}": an option ticked elsewhere stays, offered here or not`, async () => {
        const page = await load({
          kind,
          opened: { [name]: { [option.mine]: false, [option.took]: true, [option.other]: false } },
          fresh: { [name]: { [option.mine]: false, [option.took]: true, [option.other]: true, [option.added]: true } },
        });
        const ticked = () => [...page.form.querySelectorAll(`[name="${name}"]:checked`)].map((box) => box.value).sort();
        try {
          page.choose(name, option.mine);
          page.field(name, option.took).checked = false;
          page.field(name, option.took).dispatchEvent(new page.window.Event("change", { bubbles: true }));
          await page.resolve(choice);

          const stored = [option.took, option.other, option.added].sort();
          const mine = [option.mine, option.other, option.added].sort();
          assert.deepEqual(ticked(), choice === "mine" ? mine : stored);
          if (choice === "mine") {
            const sent = kind === "dashboard" ? page.patches[0] : page.owed();
            assert.deepEqual(sent.getAll(name).sort(), mine);
            assert.deepEqual(sent.getAll(`base_${name}`).sort(), stored);
          } else {
            assert.deepEqual(page.patches, []);
          }
        } finally {
          page.dom.window.close();
        }
      });
    }
  }
}

test("a symptom ticked here and archived since keeps its tick beside an added one", async () => {
  const page = await load({
    opened: { symptom_ids: { 1: false, 2: false } },
    fresh: { symptom_ids: { 1: false, 3: true } },
  });
  try {
    page.choose("symptom_ids", "2");
    await page.resolve("mine");

    assert.deepEqual(page.patches[0].getAll("symptom_ids").sort(), ["2", "3"]);
    assert.deepEqual(page.patches[0].getAll("base_symptom_ids"), ["3"]);
    assert.ok(page.patches[0].getAll("shown_symptom").includes("2.name"));
  } finally {
    page.dom.window.close();
  }
});

// The server refuses a symptom sent under a name it no longer has.
test("a symptom chosen under its old name does not go out under the new one", async () => {
  const page = await load({
    opened: { symptom_ids: { 1: false, 2: false } },
    fresh: { symptom_ids: { 1: [false, "renamed"], 2: [false, "renamed"], 3: true } },
  });
  try {
    page.choose("symptom_ids", "1");
    await page.resolve("mine");

    const shown = page.patches[0].getAll("shown_symptom");
    assert.ok(shown.includes("1.name"), String(shown));
    assert.ok(shown.includes("2.renamed"), String(shown));
  } finally {
    page.dom.window.close();
  }
});

test("a field hidden since the page was opened keeps its value and is not sent", async () => {
  const page = await load({ opened: { mood: "3", notes: "shown note" }, fresh: { mood: "5" } });
  try {
    page.choose("mood", "4");
    await page.resolve("theirs");

    assert.equal(page.field("notes").value, "shown note");
    assert.equal(page.field("mood", "5").checked, true);
    assert.deepEqual(page.patches, []);
  } finally {
    page.dom.window.close();
  }
});

// The text has nowhere else to be, so the form keeps its own fields. What the
// form still cannot show is neither sent nor claimed to have been seen.
test("text typed in a field hidden since is kept beside a field shown again", async () => {
  const page = await load({
    opened: { mood: "3", notes: "shown note" },
    fresh: { mood: "5", lh_test: "positive" },
    answers: [{ status: 409, text: CONFLICT }],
  });
  try {
    page.type("typed note");
    await page.resolve("theirs");

    assert.equal(page.field("notes").value, "typed note");
    assert.equal(page.field("shown_day").value, "a.b.c.d");
    assert.equal(page.patches.length, 1);
    assert.deepEqual(stated(page.patches[0]), ["notes"]);
    assert.equal(page.patches[0].get("base_notes"), "shown note");
  } finally {
    page.dom.window.close();
  }
});

// A save whose answer was lost can land after the choice and undo it.
test("taking the other version replaces a save still under way", async () => {
  const page = await load({
    opened: { mood: "3", notes: "A" },
    fresh: { mood: "5", notes: "C" },
    answers: ["lost", { status: 409, text: CONFLICT }],
  });
  try {
    page.choose("mood", "4");
    await page.leave();
    page.form.__ovumcyAutosaveInFlight = null;
    page.type("B");
    await page.leave();
    await page.resolve("theirs");

    assert.equal(page.patches.length, 3);
    const last = page.patches[2];
    assert.equal(last.get("mood"), "5");
    assert.equal(last.get("base_mood"), "5");
    assert.match(last.get("save_order"), /\.3\.1$/, "it comes after the first save");
  } finally {
    page.dom.window.close();
  }
});

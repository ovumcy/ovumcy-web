// What a day page names it answers for. The delete control sends back the kinds
// of hidden data its question named, so the two change together; a symptom goes
// out by id with the name it was shown under, and a refused one is read again.

import test from "node:test";
import assert from "node:assert/strict";
import { readAppBundle, loadDOMWithScript } from "./_helpers.mjs";

const APP_BUNDLE = readAppBundle();
const TODAY = "2026-08-12";
const RENAMED_KEY = "daylog.save_symptom_renamed";
const REFUSAL = `<div class="status-error" data-flash-key="${RENAMED_KEY}" data-flash-status="error">Renamed.</div>`;

function option(id, name, { checked = false } = {}) {
  return `<label class="choice-option">
    <input type="hidden" name="shown_symptom" value="${id}.shown-${name}">
    <input type="checkbox" name="symptom_ids" value="${id}" data-symptom-name="${name}" ${checked ? "checked" : ""}>
    <span class="chip" title="${name}"><span class="symptom-icon">${name[0]}</span><span class="symptom-label">${name}</span></span>
  </label>`;
}

function journal(options, { notes = "" } = {}) {
  return `<div data-dashboard-editor><form hx-put="/api/v1/days/${TODAY}" data-save-feedback data-dashboard-save-form
      data-dashboard-date="${TODAY}" data-today-entry-exists="true" data-day-conflict-refresh-url="/dashboard">
      <input type="hidden" name="csrf_token" value="unit-test-token">
      <input type="hidden" name="day_form_account" value="unit-test-account-binding">
      <input type="hidden" name="shown_day" value="a.b.c.d">
      ${options.join("")}
      <textarea name="notes" data-dashboard-notes>${notes}</textarea>
      <div id="save-status" class="save-status" aria-live="polite"></div>
      <div data-dashboard-autosave-indicator data-autosave-state="idle"></div>
    </form></div>`;
}

async function load(body, { fresh = "", answers = [] } = {}) {
  const calls = [];
  const dom = await loadDOMWithScript(APP_BUNDLE, {
    html: `<!doctype html><html><head><meta name="csrf-token" content="unit-test-token"></head><body>${body}</body></html>`,
    beforeRun: (window) => {
      window.fetch = (url, init = {}) => {
        calls.push({ url: String(url), init });
        const answer = (init.method || "GET") === "GET" ? { status: 200, text: fresh } : answers.shift() || { status: 200, text: "" };
        return Promise.resolve({
          ok: answer.status < 300,
          status: answer.status,
          headers: { get: () => null },
          text: () => Promise.resolve(answer.text),
        });
      };
    },
  });
  return { window: dom.window, document: dom.window.document, calls };
}

const settle = () => new Promise((resolve) => setTimeout(resolve, 0));

async function save(window) {
  window.dispatchEvent(new window.Event("pagehide"));
  for (let turn = 0; turn < 6; turn += 1) {
    await settle();
  }
}

function patches(calls) {
  return calls.filter((call) => call.init.method === "PATCH").map((call) => new URLSearchParams(String(call.init.body)));
}

function tick(window, id, checked = true) {
  const box = window.document.querySelector(`input[name="symptom_ids"][value="${id}"]`);
  box.checked = checked;
  box.dispatchEvent(new window.Event("change", { bubbles: true }));
}

function type(window, value) {
  const notes = window.document.querySelector("textarea");
  notes.value = value;
  notes.dispatchEvent(new window.Event("input", { bubbles: true }));
}

test("the names shown go out with a changed symptom, and with nothing else", async () => {
  const { window, calls } = await load(journal([option(1, "Cramps"), option(2, "Nausea")]));
  type(window, "typed");
  await save(window);
  assert.equal(patches(calls)[0].has("shown_symptom"), false, "a save that changes no symptom names none");
  tick(window, 2);
  await save(window);
  const body = patches(calls)[1];
  assert.deepEqual(body.getAll("symptom_ids"), ["2"]);
  assert.deepEqual(body.getAll("shown_symptom"), ["1.shown-Cramps", "2.shown-Nausea"]);
  window.close();
});

test("a refused renamed symptom is shown under its new name, unticked, and the typed text stays", async () => {
  const { window, document, calls } = await load(journal([option(1, "Cramps"), option(2, "Nausea"), option(3, "Fever", { checked: true })]), {
    fresh: journal([option(1, "Migraine"), option(2, "Nausea"), option(3, "Fever", { checked: true })], { notes: "theirs" }),
    answers: [{ status: 409, text: REFUSAL }],
  });
  type(window, "typed");
  tick(window, 1);
  tick(window, 2);
  await save(window);

  const box = (id) => document.querySelector(`input[name="symptom_ids"][value="${id}"]`);
  const renamed = box(1).closest(".choice-option");
  assert.equal(box(1).checked, false, "the old name's tick is not carried to the new one");
  assert.equal(box(1).getAttribute("data-symptom-name"), "Migraine");
  assert.equal(renamed.querySelector(".symptom-label").textContent, "Migraine");
  assert.equal(renamed.querySelector(".symptom-icon").textContent, "M");
  assert.equal(renamed.querySelector(".chip").getAttribute("title"), "Migraine");
  assert.equal(box(2).checked, true, "a symptom that kept its name stays as chosen");
  assert.equal(box(3).checked, true);
  assert.equal(document.querySelector("textarea").value, "typed");
  assert.ok(document.querySelector(`[data-notice-key="${RENAMED_KEY}"]`), "the page says why");

  tick(window, 1);
  await save(window);
  const last = patches(calls).at(-1);
  assert.deepEqual(last.getAll("symptom_ids"), ["1", "2", "3"]);
  assert.ok(last.getAll("shown_symptom").includes("1.shown-Migraine"));
  assert.equal(last.get("notes"), "typed");
  window.close();
});

test("a refused symptom archived as well goes back to what is stored, and the rest is saved", async () => {
  const { window, document, calls } = await load(journal([option(1, "Cramps"), option(2, "Nausea"), option(3, "Fever")]), {
    fresh: journal([option(1, "Migraine"), option(3, "Fever")]),
    answers: [{ status: 409, text: REFUSAL }, { status: 409, text: REFUSAL }],
  });
  const ticked = () => [...document.querySelectorAll('input[name="symptom_ids"]:checked')].map((box) => box.value);
  for (const id of [1, 2, 3]) {
    tick(window, id);
  }
  await save(window);
  assert.deepEqual(ticked(), ["2", "3"], "the renamed one on offer explains the refusal; the archived one keeps its tick");

  type(window, "typed");
  await save(window);
  assert.deepEqual(ticked(), ["3"], "nothing on offer explains the second refusal");
  type(window, "typed again");
  await save(window);
  const last = patches(calls).at(-1);
  assert.deepEqual(last.getAll("symptom_ids"), ["3"]);
  assert.equal(last.get("notes"), "typed again");
  window.close();
});

test("a page that cannot be read again keeps the names and the ticks", async () => {
  const { window, document } = await load(journal([option(1, "Cramps")]), { fresh: "<p>sign in</p>" });
  tick(window, 1);
  const form = document.querySelector("form");
  assert.equal(await window.__ovumcyRefreshRenamedSymptoms(form), false);
  window.fetch = () => Promise.reject(new Error("offline"));
  assert.equal(await window.__ovumcyRefreshRenamedSymptoms(form), false);
  form.removeAttribute("data-day-conflict-refresh-url");
  assert.equal(await window.__ovumcyRefreshRenamedSymptoms(form), false);
  assert.equal(document.querySelector('input[name="symptom_ids"]').checked, true);
  assert.equal(document.querySelector('input[name="shown_symptom"]').value, "1.shown-Cramps");
  window.close();
});

const clearButton = (question, hidden) => `<button type="button" data-dashboard-clear-button data-dashboard-date="${TODAY}"
    hx-confirm="${question}" hx-vals='{"day_form_account":"acc","shown_day":"a.b.c.d","delete_hidden":"${hidden}"}'></button>`;
const editorDay = (question, hidden) => `<form data-day-editor-form data-day-editor-date="${TODAY}" hx-put="/api/v1/days/${TODAY}">
    <input type="hidden" name="shown_day" value="a.b.c.d"></form>
    <form data-day-delete-form data-day-delete-date="${TODAY}" hx-confirm="${question}">
    <input type="hidden" name="shown_day" value="a.b.c.d"><input type="hidden" name="delete_hidden" value="${hidden}"></form>`;

for (const [surface, control, form, hiddenOf] of [
  [
    "dashboard",
    (question, hidden) => journal([]) + clearButton(question, hidden),
    "[data-dashboard-save-form]",
    (document) => JSON.parse(document.querySelector("[data-dashboard-clear-button]").getAttribute("hx-vals")).delete_hidden,
  ],
  [
    "calendar",
    editorDay,
    "[data-day-editor-form]",
    (document) => document.querySelector('[data-day-delete-form] input[name="delete_hidden"]').value,
  ],
]) {
  test(`${surface}: the delete control asks and names the same thing after a save and after a fresh read`, async () => {
    const { window, document } = await load(control("Delete?", ""));
    const day = document.querySelector(form);
    const question = () => document.querySelector("[hx-confirm]").getAttribute("hx-confirm");
    window.__ovumcyApplyPeriodOffConfirmHeader(day, "", "", encodeURIComponent("Delete? Also Notes."), "notes");
    assert.deepEqual([question(), hiddenOf(document)], ["Delete? Also Notes.", "notes"]);
    // An answer without the question changes neither.
    window.__ovumcyApplyPeriodOffConfirmHeader(day, "", "", null, "bbt");
    assert.deepEqual([question(), hiddenOf(document)], ["Delete? Also Notes.", "notes"]);

    const fresh = new window.DOMParser().parseFromString(control("Delete? Also BBT.", "bbt"), "text/html");
    window.__ovumcyAdoptDeleteConfirm(day, fresh.querySelector(form));
    assert.deepEqual([question(), hiddenOf(document)], ["Delete? Also BBT.", "bbt"]);
    window.close();
  });
}

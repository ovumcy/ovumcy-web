// A day form was opened, and since then symptoms it offers were renamed, archived or
// removed elsewhere. A refusal names the renamed ones: only their choice goes back to
// what is stored, and every other one is stored by the next save. The server here
// answers by the rules of the real one (refuseRenamedSymptoms, FetchPickerSymptoms).

import test from "node:test";
import assert from "node:assert/strict";
import { readAppBundle, loadDOMWithScript, htmx4Detail } from "./_helpers.mjs";

const APP_BUNDLE = readAppBundle();
const TODAY = "2026-08-12";
const DAY_URL = `/api/v1/days/${TODAY}`;
const SURFACES = ["dashboard", "calendar"];
const RENAMED = "daylog.save_symptom_renamed";
const CONFLICT = "daylog.save_conflict";
const INVALID = "dashboard.error.invalid_day_entry";

const settle = async () => {
  for (let turn = 0; turn < 8; turn += 1) {
    await new Promise((resolve) => setTimeout(resolve, 0));
  }
};
const sorted = (ids) => [...ids].map(String).sort();
const refusal = (key) => `<div class="status-error" data-flash-key="${key}" data-flash-status="error">Refused.</div>`;

class Server {
  constructor(stored) {
    this.symptoms = new Map(["Amber", "Blue", "Coral", "Denim", "Ebony", "Fuchsia", "Cramps"].map((name, index) => [String(index + 1), { name }]));
    this.stored = sorted(stored);
    this.notes = "";
    this.answers = [];
  }

  rename(id) {
    this.symptoms.get(String(id)).name += " new";
  }

  archive(id) {
    this.symptoms.get(String(id)).archived = true;
  }

  page(surface) {
    const options = [...this.symptoms].filter(([id, symptom]) => !symptom.archived || this.stored.includes(id)).map(
      ([id, { name }]) => `<label class="choice-option"><input type="hidden" name="shown_symptom" value="${id}.shown ${name}">
        <input type="checkbox" name="symptom_ids" value="${id}" data-symptom-name="${name}" ${this.stored.includes(id) ? "checked" : ""}>
        <span class="chip" title="${name}"><span class="symptom-icon">*</span><span class="symptom-label">${name}</span></span></label>`,
    );
    const marker = surface === "dashboard"
      ? `data-dashboard-save-form data-dashboard-date="${TODAY}" data-today-entry-exists="true"`
      : `data-day-editor-form data-day-editor-date="${TODAY}"`;
    return `<div ${surface === "dashboard" ? "data-dashboard-editor" : ""}><form ${marker} hx-put="${DAY_URL}" data-save-feedback
        data-day-conflict-refresh-url="/fresh"><input type="hidden" name="csrf_token" value="t">
      <input type="hidden" name="shown_day" value="a.b.c.d">${options.join("")}
      <textarea name="notes">${this.notes}</textarea><div class="save-status" aria-live="polite"></div>
      <div data-dashboard-autosave-indicator data-autosave-state="idle"></div></form></div>`;
  }

  patch(body) {
    const answer = this.judge(body);
    this.answers.push(answer.key || answer.status);
    return answer;
  }

  judge(body) {
    const ids = (name) => sorted(body.getAll(name).filter(Boolean));
    const written = body.has("symptom_ids") ? ids("symptom_ids") : this.stored;
    if (written.some((id) => !this.symptoms.has(id))) {
      return { status: 400, key: INVALID };
    }
    const moved = (stored, base, value) => stored !== base && stored !== value;
    if (
      (body.has("symptom_ids") && moved(`${this.stored}`, `${ids("base_symptom_ids")}`, `${written}`)) ||
      (body.has("notes") && moved(this.notes, body.get("base_notes"), body.get("notes")))
    ) {
      return { status: 409, key: CONFLICT };
    }
    const shown = body.getAll("shown_symptom");
    const renamed = [...this.symptoms].filter(([id, { name }]) =>
      written.includes(id) !== this.stored.includes(id) && !shown.includes(`${id}.shown ${name}`));
    if (renamed.length > 0) {
      return { status: 409, key: RENAMED, renamed: renamed.map(([id]) => id).join(",") };
    }
    this.stored = written;
    this.notes = body.get("notes") ?? this.notes;
    return { status: 200 };
  }
}

async function open(surface, stored = []) {
  const server = new Server(stored);
  const dom = await loadDOMWithScript(APP_BUNDLE, {
    html: `<!doctype html><html><head><meta name="csrf-token" content="t"></head><body>${server.page(surface)}</body></html>`,
    beforeRun: (window) => {
      window.fetch = (url, init = {}) => {
        const answer = init.method === "PATCH" ? server.patch(new URLSearchParams(String(init.body))) : { status: 200, text: server.page(surface) };
        return Promise.resolve({
          ok: answer.status < 400,
          status: answer.status,
          headers: { get: (name) => (name === "X-Ovumcy-Symptoms-Renamed" && answer.renamed) || null },
          text: () => Promise.resolve(answer.key ? refusal(answer.key) : answer.text || ""),
        });
      };
    },
  });
  const { window } = dom;
  const form = window.document.querySelector("form");
  const box = (id) => form.querySelector(`[name="symptom_ids"][value="${id}"]`);

  // One request of htmx, answered when the test says so.
  function htmxSave() {
    const { ctx } = htmx4Detail({ elt: form, target: form, request: { method: "PUT", action: DAY_URL, body: new window.FormData(form) } });
    const fire = (name) => form.dispatchEvent(new window.CustomEvent(name, { bubbles: true, detail: { ctx } }));
    fire("htmx:config:request");
    ctx.request.body = new window.URLSearchParams(ctx.request.body);
    return {
      send: () => fire("htmx:before:request"),
      async answer() {
        const answer = server.patch(new URLSearchParams(String(ctx.request.body)));
        ctx.status = "response received";
        ctx.response = {
          status: answer.status,
          headers: { get: (name) => (name === "X-Ovumcy-Symptoms-Renamed" && answer.renamed) || null },
        };
        ctx.text = answer.key ? refusal(answer.key) : "";
        if (answer.key) {
          fire("htmx:response:error");
        }
        fire("htmx:finally:request");
        await settle();
      },
    };
  }

  async function save() {
    if (surface === "dashboard") {
      window.dispatchEvent(new window.Event("pagehide"));
      return settle();
    }
    const request = htmxSave();
    request.send();
    return request.answer();
  }

  // "Keep mine" in the calendar presses Save again.
  let pressed = null;
  form.requestSubmit = () => {
    pressed = save();
  };

  return {
    server,
    window,
    box,
    htmxSave,
    set(id, checked) {
      box(id).checked = checked;
      box(id).dispatchEvent(new window.Event("change", { bubbles: true }));
    },
    type(value) {
      const notes = form.querySelector("textarea");
      notes.value = value;
      notes.dispatchEvent(new window.Event("input", { bubbles: true }));
    },
    save,
    async autosave() {
      window.__ovumcyRetryDashboardAutosave(form);
      await settle();
    },
    async choose(choice) {
      await window.__ovumcyResolveDaySaveConflict(form, choice);
      await pressed;
      await settle();
    },
    notice: () => form.querySelector("[data-notice-key]")?.getAttribute("data-notice-key") ?? "",
    ticked: () => sorted([...form.querySelectorAll('[name="symptom_ids"]:checked')].map((input) => input.value)),
  };
}

// 1 Amber … 6 Fuchsia are the owner's own, 7 is built in.
const MIXTURES = {
  "archived only": { tick: [1, 2], archive: [1, 2], refused: false, after: [1, 2] },
  "one renamed and archived, one archived": { tick: [1, 2], rename: [1], archive: [1, 2], after: [2] },
  "the same, ticked in the other order": { tick: [2, 1], rename: [1], archive: [1, 2], after: [2] },
  "one renamed and on offer, one archived": { tick: [1, 2], rename: [1], archive: [2], after: [2] },
  "one renamed and on offer, one renamed and archived, one archived, one untouched elsewhere": {
    tick: [1, 2, 3, 7], rename: [1, 2], archive: [2, 3], after: [3, 7],
  },
  "several of each": { tick: [1, 2, 3, 4, 5, 6, 7], rename: [1, 2, 3, 4], archive: [3, 4, 5, 6], after: [5, 6, 7] },
  "a renamed one that was left alone": { tick: [2], rename: [1], archive: [1], refused: false, after: [2] },
  "taken off, one renamed and archived, one archived": { stored: [1, 2], untick: [1, 2], rename: [1], archive: [1, 2], after: [1] },
  "taken off and ticked": { stored: [1, 2], untick: [1, 2], tick: [3, 4], rename: [1, 3], archive: [1, 2, 3, 4], after: [1, 4] },
};

for (const surface of SURFACES) {
  for (const [name, mixture] of Object.entries(MIXTURES)) {
    test(`${surface}: ${name}`, async () => {
      const { stored = [], tick = [], untick = [], rename = [], archive = [], refused = true, after } = mixture;
      const page = await open(surface, stored);
      try {
        rename.forEach((id) => page.server.rename(id));
        archive.forEach((id) => page.server.archive(id));
        tick.forEach((id) => page.set(id, true));
        untick.forEach((id) => page.set(id, false));
        await page.save();
        if (refused) {
          assert.deepEqual(page.server.stored, sorted(stored), "a refusal writes nothing");
          assert.equal(page.notice(), RENAMED, "the page says that nothing was saved");
          assert.deepEqual(page.ticked(), sorted(after), "only a renamed one goes back");
          page.type("typed");
          await page.save();
        }
        assert.deepEqual(page.server.answers, refused ? [RENAMED, 200] : [200]);
        assert.deepEqual(page.server.stored, sorted(after));
        assert.deepEqual(page.ticked(), sorted(after), "the page shows what is stored");
      } finally {
        page.window.close();
      }
    });
  }

  test(`${surface}: a removed one is refused until it is taken off, and holds nothing else back`, async () => {
    const page = await open(surface);
    try {
      page.server.symptoms.delete("1");
      page.server.rename(2);
      page.server.archive(3);
      [1, 2, 3].forEach((id) => page.set(id, true));
      await page.save();
      assert.deepEqual(page.ticked(), ["1", "2", "3"]);
      page.set(1, false);
      await page.save();
      assert.deepEqual(page.ticked(), ["3"]);
      page.type("typed");
      await page.save();
      assert.deepEqual(page.server.answers, [INVALID, RENAMED, 200]);
      assert.deepEqual(page.server.stored, ["3"]);
    } finally {
      page.window.close();
    }
  });

  test(`${surface}: an archived one ticked again under its old name is refused alone each time`, async () => {
    const page = await open(surface);
    try {
      page.server.rename(1);
      page.server.archive(1);
      page.server.archive(2);
      [1, 2].forEach((id) => page.set(id, true));
      await page.save();
      page.set(1, true);
      await page.save();
      assert.deepEqual(page.ticked(), ["2"]);
      page.type("typed");
      await page.save();
      assert.deepEqual(page.server.answers, [RENAMED, RENAMED, 200]);
      assert.deepEqual(page.server.stored, ["2"]);
    } finally {
      page.window.close();
    }
  });

  // Another symptom was ticked elsewhere too, so the save meets the conflict question first.
  for (const [choice, after] of [["mine", ["2", "7"]], ["theirs", ["7"]]]) {
    test(`${surface}: "${choice}" with a renamed and an archived one`, async () => {
      const page = await open(surface);
      try {
        page.server.rename(1);
        page.server.archive(1);
        page.server.archive(2);
        page.server.stored = ["7"];
        [1, 2].forEach((id) => page.set(id, true));
        await page.save();
        assert.equal(page.notice(), CONFLICT);
        await page.choose(choice);
        page.type("typed");
        for (let press = 0; press < 2 && page.server.notes !== "typed"; press += 1) {
          await page.save();
        }
        assert.deepEqual(page.server.stored, after);
        assert.deepEqual(page.ticked(), after);
        assert.equal(page.server.notes, "typed");
      } finally {
        page.window.close();
      }
    });
  }

  test(`${surface}: "theirs" about another field keeps the tick of an archived one`, async () => {
    const page = await open(surface);
    try {
      page.server.rename(1);
      page.server.archive(1);
      page.server.archive(2);
      page.server.notes = "theirs";
      [1, 2].forEach((id) => page.set(id, true));
      page.type("mine");
      await page.save();
      assert.equal(page.notice(), CONFLICT);
      await page.choose("theirs");
      for (let press = 0; press < 2 && page.server.stored.length === 0; press += 1) {
        await page.save();
      }
      assert.deepEqual(page.server.stored, ["2"]);
      assert.equal(page.server.notes, "theirs");
    } finally {
      page.window.close();
    }
  });
}

// htmx holds a save pressed while another is open. By the time it goes out the form
// may show the new name; the tick was made under the old one.
test("a held save sends the names its symptoms were chosen under", async () => {
  const page = await open("dashboard");
  try {
    page.server.rename(1);
    page.server.archive(2);
    [1, 2].forEach((id) => page.set(id, true));
    const first = page.htmxSave();
    first.send();
    const held = page.htmxSave();
    await page.autosave();
    assert.deepEqual(page.ticked(), ["2"], "the form shows the new name, unticked");
    await first.answer();
    held.send();
    await held.answer();
    assert.deepEqual(page.server.answers, [RENAMED, RENAMED, RENAMED]);
    assert.deepEqual(page.server.stored, []);
    page.type("typed");
    await page.save();
    assert.deepEqual(page.server.stored, ["2"]);
  } finally {
    page.window.close();
  }
});

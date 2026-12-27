// Generated sequences of what two open dashboards can do to one day while their
// saves are delayed, overtake each other, lose their answer or are refused, and
// while Settings hides and shows fields. The pages are the real bundle; the server
// is a small model of the real one's rules, whose own sequences run in Go
// (day_save_sequences_test.go). What has to hold:
//
//   - a value a page was told is saved is the stored one, until the other page or
//     a later save of the same page changes it;
//   - no save removes a value its page never showed;
//   - a page with nothing owed, open or refused shows what is stored, except
//     where the other page changed it since.
//
// Two known limits are left out: nothing here asks whether the last edit of a page
// that is closed for good was stored.
//
//   - Closing save refused whole: a field hidden since, a symptom renamed since, a
//     value whose period or temperature is gone, or an un-tick that reaches more
//     days refuses the other edits of that save too, and the page is not there to
//     say so.
//   - Restart between two saves: the model server never forgets the order. A real
//     one does when it restarts, and then refuses the closing save that needs it.
//
// Every sequence is its seed. OVUMCY_DAY_SEQUENCES runs that many instead of the
// short list, OVUMCY_DAY_SEQUENCES_FROM starts at another seed.

import test from "node:test";
import assert from "node:assert/strict";
import { readAppBundle, loadDOMWithScript } from "./_helpers.mjs";

const APP_BUNDLE = readAppBundle();
const TODAY = "2026-08-12";
const DAY_URL = `/api/v1/days/${TODAY}`;
const STEPS = 60;
const PER_TEST = 20;
const COUNT = Number(process.env.OVUMCY_DAY_SEQUENCES) || 40;
const FROM = Number(process.env.OVUMCY_DAY_SEQUENCES_FROM) || 1;

const FIELDS = {
  mood: ["", "2", "3", "4", "5"],
  notes: ["", "one", "two", "three"],
  lh_test: ["", "negative", "positive"],
};
const NAMES = Object.keys(FIELDS);
const HIDEABLE = ["notes", "lh_test"];

// mulberry32: small, and the same in every Node.
function generator(seed) {
  let state = seed >>> 0;
  const next = () => {
    state = (state + 0x6d2b79f5) >>> 0;
    let mixed = Math.imul(state ^ (state >>> 15), state | 1);
    mixed ^= mixed + Math.imul(mixed ^ (mixed >>> 7), mixed | 61);
    return ((mixed ^ (mixed >>> 14)) >>> 0) / 4294967296;
  };
  return { below: (limit) => Math.floor(next() * limit), pick: (list) => list[Math.floor(next() * list.length)] };
}

function radios(name, value) {
  return FIELDS[name]
    .filter(Boolean)
    .map((option) => `<input type="radio" name="${name}" value="${option}" ${option === value ? "checked" : ""}>`)
    .join("");
}

function render(server) {
  const shown = (name) => !server.hidden.has(name);
  return `<!doctype html><html><head><meta name="csrf-token" content="t"></head><body>
    <div data-dashboard-editor><form hx-put="${DAY_URL}" data-save-feedback data-dashboard-save-form
      data-dashboard-date="${TODAY}" data-today-entry-exists="true" data-day-conflict-refresh-url="/fresh">
      <input type="hidden" name="csrf_token" value="t">
      <input type="hidden" name="day_form_account" value="a">
      <input type="hidden" name="shown_day" value="a.b.c.d">
      ${radios("mood", server.row.mood)}
      ${shown("lh_test") ? radios("lh_test", server.row.lh_test) : ""}
      ${shown("notes") ? `<textarea name="notes" data-dashboard-notes>${server.row.notes}</textarea>` : ""}
      <div class="save-status" aria-live="polite"></div>
      <div data-dashboard-autosave-indicator data-autosave-state="idle"></div>
    </form></div></body></html>`;
}

const refusal = (key) => ({ status: 409, text: `<div class="status-error" data-flash-key="${key}" data-flash-status="error">no</div>` });

// The rules of the real server that order and compare the saves of a day.
class ModelServer {
  row = { mood: "3", notes: "stored", lh_test: "positive" };
  hidden = new Set();
  forms = new Map();

  order(body) {
    const [page, form, number, open] = body.get("save_order").split(".");
    return { form: `${page}.${form}`, number: Number(number), open: Number(open) };
  }

  write(body) {
    const order = this.order(body);
    const record = this.forms.get(order.form) || { last: 0, left: {} };
    if (record.last >= order.number) {
      return refusal("daylog.save_replaced");
    }
    const named = NAMES.filter((name) => body.has(name));
    if (named.some((name) => this.hidden.has(name))) {
      return refusal("daylog.field_hidden");
    }
    const own = (name) => record.left[name] && record.left[name].number >= order.open && record.left[name].value === this.row[name];
    if (named.some((name) => body.get(`base_${name}`) !== this.row[name] && !own(name))) {
      return refusal("daylog.save_conflict");
    }
    record.last = order.number;
    named.forEach((name) => {
      this.row[name] = body.get(name);
      record.left[name] = { number: order.number, value: this.row[name] };
    });
    this.forms.set(order.form, record);
    return { status: 200, text: "" };
  }
}

const settle = async () => {
  for (let turn = 0; turn < 4; turn += 1) {
    await new Promise((resolve) => setImmediate(resolve));
  }
};

class Page {
  timers = [];
  calls = 0;
  seen = Object.fromEntries(NAMES.map((name) => [name, new Set()]));

  constructor(world, id) {
    this.world = world;
    this.id = id;
  }

  async open() {
    this.dom = await loadDOMWithScript(APP_BUNDLE, {
      html: render(this.world.server),
      beforeRun: (window) => {
        window.fetch = (url, init = {}) => this.fetch(String(url), init);
        window.setTimeout = (run) => this.timers.push(run);
        window.clearTimeout = (id) => {
          this.timers[id - 1] = null;
        };
        window.setInterval = () => 0;
      },
    });
    this.window = this.dom.window;
    this.form = this.window.document.querySelector("form");
    this.look();
  }

  fetch(url, init) {
    if ((init.method || "GET") === "GET") {
      if (url === "/fresh") {
        // "Keep mine" is said over the day as it is now, about the fields the
        // form has; one it lacks is a value its owner has not been asked about.
        Object.keys(this.values())
          .filter((name) => !this.world.server.hidden.has(name))
          .forEach((name) => this.seen[name].add(this.world.server.row[name]));
      }
      return Promise.resolve(this.response({ status: 200, text: url === "/fresh" ? render(this.world.server) : "" }));
    }
    return new Promise((resolve, reject) => {
      const save = { page: this, number: (this.calls += 1), body: new URLSearchParams(String(init.body)), resolve, reject };
      this.world.wire.push(save);
      this.world.note(`page ${this.id} sends ${save.number}: ${[...save.body].filter(([name]) => /^(base_)?(mood|notes|lh_test)$|^save_order/.test(name)).join(" ")}`);
    });
  }

  response({ status, text }) {
    return { ok: status < 300, status, headers: { get: () => null }, text: () => Promise.resolve(text) };
  }

  values() {
    const values = {};
    NAMES.forEach((name) => {
      const controls = [...this.form.querySelectorAll(`[name="${name}"]`)];
      if (controls.length > 0) {
        values[name] = name === "notes" ? controls[0].value : (controls.find((control) => control.checked) || { value: "" }).value;
      }
    });
    return values;
  }

  look() {
    Object.entries(this.values()).forEach(([name, value]) => this.seen[name].add(value));
  }

  edit(name, value) {
    const type = name === "notes" ? "input" : "change";
    let control = this.form.querySelector(`[name="${name}"]`);
    if (name === "notes") {
      control.value = value;
    } else {
      control = this.form.querySelector(`[name="${name}"][value="${value}"]`);
      control.checked = true;
    }
    control.dispatchEvent(new this.window.Event(type, { bubbles: true }));
  }

  runTimers() {
    const due = this.timers.filter(Boolean);
    this.timers.fill(null);
    due.forEach((run) => run());
  }

  indicator() {
    return this.form.querySelector("[data-dashboard-autosave-indicator]").getAttribute("data-autosave-state");
  }

  owesNothing() {
    return this.form.dataset.autosaveDirty !== "true" && ["saved", "idle"].includes(this.indicator()) &&
      !this.world.wire.some((save) => save.page === this) && !this.world.unanswered.some((save) => save.page === this);
  }
}

class World {
  server = new ModelServer();
  wire = [];
  unanswered = [];
  claims = [];
  // The last accepted save that changed or named each field.
  writer = {};
  accepted = 0;
  refused = 0;

  constructor(seed) {
    this.random = generator(seed);
    this.trace = [`seed ${seed}`];
  }

  note(line) {
    this.trace.push(`  ${line}`);
  }

  check(holds, message) {
    assert.ok(holds, `${message}\n${this.trace.join("\n")}`);
  }

  take(list) {
    return list.splice(this.random.below(list.length), 1)[0];
  }

  deliver(save) {
    const before = { ...this.server.row };
    save.answer = this.server.write(save.body);
    const after = this.server.row;
    this.note(`${save.number} of page ${save.page.id} arrives: ${save.answer.status} ${save.answer.status < 300 ? JSON.stringify(after) : save.answer.text.match(/key="([^"]*)/)[1]}`);
    if (!save.lost) {
      this.unanswered.push(save);
    }
    if (save.answer.status >= 300) {
      this.refused += 1;
      return;
    }
    this.accepted += 1;
    NAMES.filter((name) => save.body.has(name)).forEach((name) => {
      this.check(
        before[name] === after[name] || before[name] === "" || save.page.seen[name].has(before[name]),
        `save ${save.number} of page ${save.page.id} removed ${name} "${before[name]}", which the page never showed`,
      );
      this.claims = this.claims.filter(
        (claim) => claim.name !== name || (claim.save.page === save.page && claim.save.number > save.number),
      );
      this.writer[name] = save;
    });
    this.claims.forEach((claim) => {
      this.check(
        after[claim.name] === claim.value,
        `page ${claim.save.page.id} was told that ${claim.name} "${claim.value}" is saved, and save ${save.number} of page ${save.page.id} left "${after[claim.name]}"`,
      );
    });
  }

  async answer(save) {
    this.note(`${save.number} of page ${save.page.id} is answered`);
    save.resolve(save.page.response(save.answer));
    await settle();
    if (save.answer.status < 300) {
      NAMES.filter((name) => save.body.has(name) && this.writer[name] === save).forEach((name) => {
        this.claims.push({ save, name, value: save.body.get(name) });
      });
    }
  }

  async step(page) {
    const roll = this.random.below(100);
    const choices = [...page.form.querySelectorAll("[data-day-conflict-choice]")];
    if (choices.length > 0 && roll < 50) {
      const choice = this.random.pick(choices);
      this.note(`page ${page.id} takes "${choice.getAttribute("data-day-conflict-choice")}"`);
      choice.dispatchEvent(new page.window.MouseEvent("click", { bubbles: true, cancelable: true }));
    } else if (roll < 30) {
      const name = this.random.pick(NAMES.filter((field) => field in page.values()));
      const value = this.random.pick(FIELDS[name].filter((option) => name === "notes" || option));
      this.note(`page ${page.id} sets ${name} to "${value}"`);
      page.edit(name, value);
    } else if (roll < 45) {
      page.runTimers();
    } else if (roll < 55) {
      this.note(`page ${page.id} is put away and comes back`);
      page.window.dispatchEvent(new page.window.Event("pagehide"));
    } else if (roll < 75 && this.wire.length > 0) {
      this.deliver(this.take(this.wire));
    } else if (roll < 85 && this.unanswered.length > 0) {
      await this.answer(this.take(this.unanswered));
    } else if (roll < 93 && this.wire.length > 0) {
      // The browser gives the request up; it may still arrive.
      const save = this.random.pick(this.wire);
      this.note(`${save.number} of page ${save.page.id} breaks off`);
      save.lost = true;
      save.reject(new TypeError("network"));
    } else if (roll < 97) {
      const name = this.random.pick(HIDEABLE);
      const hide = this.random.below(2) === 0;
      this.note(`settings: ${name} hidden ${hide}`);
      this.server.hidden[hide ? "add" : "delete"](name);
    }
    await settle();
    page.look();
  }

  // Everything still on its way arrives and is answered.
  async finish(pages) {
    for (let round = 0; round < 40; round += 1) {
      while (this.wire.length > 0) {
        this.deliver(this.take(this.wire));
      }
      while (this.unanswered.length > 0) {
        await this.answer(this.take(this.unanswered));
      }
      pages.forEach((page) => page.runTimers());
      await settle();
      if (this.wire.length === 0 && pages.every((page) => page.timers.every((timer) => !timer))) {
        break;
      }
    }
    pages.filter((page) => page.owesNothing()).forEach((page) => {
      Object.entries(page.values()).forEach(([name, value]) => {
        const elsewhere = this.writer[name] && this.writer[name].page !== page;
        this.check(value === this.server.row[name] || elsewhere, `page ${page.id} owes nothing, shows ${name} "${value}", and "${this.server.row[name]}" is stored`);
      });
    });
  }
}

async function run(seed) {
  const world = new World(seed);
  const pages = [new Page(world, 1), new Page(world, 2)];
  try {
    for (const page of pages) {
      HIDEABLE.forEach((name) => world.server.hidden[world.random.below(3) === 0 ? "add" : "delete"](name));
      world.note(`page ${page.id} opens without ${[...world.server.hidden]}`);
      await page.open();
    }
    for (let step = 0; step < STEPS; step += 1) {
      await world.step(world.random.pick(pages));
    }
    await world.finish(pages);
  } finally {
    pages.forEach((page) => page.dom && page.dom.window.close());
  }
  return world;
}

// The helpers hold on to every window of a test until it ends, so a long run is
// many tests.
for (let first = FROM; first < FROM + COUNT; first += PER_TEST) {
  const last = Math.min(first + PER_TEST, FROM + COUNT) - 1;
  test(`generated sequences ${first}-${last} keep what was saved and what no page showed`, async () => {
    let accepted = 0;
    let refused = 0;
    for (let seed = first; seed <= last; seed += 1) {
      const world = await run(seed);
      accepted += world.accepted;
      refused += world.refused;
    }
    assert.ok(accepted > last - first && refused > 0, `${accepted} accepted, ${refused} refused`);
  });
}

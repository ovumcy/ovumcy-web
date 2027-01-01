import { expect, test, type Page, type Request } from './support/fixtures';
import { apiOriginHeader } from './support/auth-helpers';
import { at } from './support/defined';
import {
  attemptDayEditorSave,
  openCalendarDayEditor,
  registerAndOnboardWithStartDaysAgo,
  todayISOFromDashboard,
} from './support/stats-helpers';

/**
 * What the page says about a save is what the database holds: a conflict answered
 * on a page opened while Settings hid some fields keeps their stored values, one
 * answered on a page opened before a symptom was added keeps that symptom, a refusal
 * for a renamed symptom keeps the ticks of the ones only archived since, a save
 * that arrives long after later ones never puts its own value back, and an answer
 * that arrives after a newer save's leaves the day clearable.
 */

/** One stored value for every kind of data an account can hide. */
const HIDEABLE = {
  sex_activity: 'protected',
  bbt: 36.61,
  bbt_time: '06:42',
  bbt_site: 'oral',
  cervical_mucus: 'creamy',
  lh_test: 'positive',
  cycle_factor_keys: ['illness'],
  notes: 'stored note',
};

async function sendJSON(page: Page, path: string, data: object, method = 'PATCH'): Promise<void> {
  const csrf = (await page.locator('meta[name="csrf-token"]').getAttribute('content')) ?? '';
  const response = await page.request.fetch(path, {
    method,
    headers: { ...apiOriginHeader(page), 'X-CSRF-Token': csrf, 'Content-Type': 'application/json' },
    data,
  });
  expect(response.status(), `${method} ${path}`).toBeLessThan(400);
}

async function showEveryField(page: Page, shown: boolean): Promise<void> {
  await sendJSON(page, '/api/v1/users/current/tracking', {
    track_bbt: shown,
    track_bbt_details: shown,
    temperature_unit: 'c',
    track_cervical_mucus: shown,
    track_lh_test: shown,
    hide_sex_chip: !shown,
    hide_cycle_factors: !shown,
    hide_notes_field: !shown,
    show_historical_phases: false,
  });
}

async function storedDay(page: Page, day: string): Promise<Record<string, unknown>> {
  const response = await page.request.get(`/api/v1/days/${day}`, { headers: { Accept: 'application/json' } });
  expect(response.status()).toBe(200);
  return (await response.json()) as Record<string, unknown>;
}

function moodOption(page: Page, form: string, value: string) {
  return page.locator(`${form} label[data-mood-option]`).filter({ has: page.locator(`input[value="${value}"]`) });
}

function isDayPatch(request: Request, day: string): boolean {
  return request.method() === 'PATCH' && new URL(request.url()).pathname === `/api/v1/days/${day}`;
}

/** Adds a symptom and ticks it on the dashboard of a second tab. */
async function tickNewSymptomElsewhere(page: Page, day: string, name: string): Promise<number> {
  const other = await page.context().newPage();
  await other.goto('/dashboard');
  const csrf = (await other.locator('meta[name="csrf-token"]').getAttribute('content')) ?? '';
  const created = await other.request.post('/api/v1/symptoms', {
    headers: { ...apiOriginHeader(other), 'X-CSRF-Token': csrf },
    form: { name },
  });
  expect(created.status()).toBeLessThan(400);
  await other.reload();
  const option = other.locator('[data-dashboard-save-form] label.choice-option').filter({ hasText: name });
  const id = Number(await option.locator('[name="symptom_ids"]').getAttribute('value'));
  const saved = other.waitForResponse((response) => isDayPatch(response.request(), day));
  await option.click();
  expect((await saved).status()).toBe(200);
  await other.close();
  return id;
}

/** The server answers the first save at once; the page gets that answer on release. */
async function holdFirstSaveAnswer(page: Page, day: string) {
  const shown: string[] = [];
  let release: () => void = () => undefined;
  const released = new Promise<void>((resolve) => {
    release = resolve;
  });
  await page.route(`**/api/v1/days/${day}*`, async (route) => {
    if (!isDayPatch(route.request(), day)) {
      await route.fallback();
      return;
    }
    const response = await route.fetch();
    expect(response.status()).toBe(200);
    const first = shown.push(response.headers()['x-ovumcy-day-shown'] ?? '') === 1;
    if (first) {
      await released;
    }
    await route.fulfill({ response });
  });
  return {
    shown,
    async releaseFirst() {
      const late = page.waitForResponse((response) => response.headers()['x-ovumcy-day-shown'] === shown[0]);
      release();
      await (await late).finished();
    },
  };
}

test.describe('a day save says what is stored', () => {
  let today: string;

  test.beforeEach(async ({ page }) => {
    await registerAndOnboardWithStartDaysAgo(page, 'day-save-truth', 40);
    today = await todayISOFromDashboard(page);
  });

  for (const surface of ['dashboard', 'calendar'] as const) {
    for (const choice of ['mine', 'theirs'] as const) {
      test(`"${choice}" on the ${surface} keeps every field the page was opened without`, async ({ page }) => {
        const form = surface === 'dashboard' ? '[data-dashboard-save-form]' : '[data-day-editor-form]';
        await showEveryField(page, true);
        await sendJSON(page, `/api/v1/days/${today}`, { ...HIDEABLE, mood: 3 });
        await showEveryField(page, false);
        const editor = surface === 'calendar' ? await openCalendarDayEditor(page, today) : null;
        if (!editor) {
          await page.goto('/dashboard');
        }
        await expect(page.locator(`${form} input[name="mood"][value="3"]`)).toBeChecked();
        await expect(page.locator(`${form} [name="notes"]`)).toHaveCount(0);

        await showEveryField(page, true);
        await sendJSON(page, `/api/v1/days/${today}`, { mood: 5 });
        await moodOption(page, form, '4').click();
        if (editor) {
          expect((await (await attemptDayEditorSave(page, today, editor)).response())?.status()).toBe(409);
        }

        const choose = page.locator(`[data-day-conflict-choice="${choice}"]`);
        await expect(choose).toBeVisible();
        const settled =
          choice === 'mine'
            ? page.waitForResponse((response) => isDayPatch(response.request(), today) && response.ok())
            : page.waitForResponse((response) => response.request().method() === 'GET' && response.ok());
        await choose.click();
        await settled;

        const mood = choice === 'mine' ? 4 : 5;
        await expect(page.locator(`${form} input[name="mood"][value="${mood}"]`)).toBeChecked();
        expect(await storedDay(page, today)).toMatchObject({ ...HIDEABLE, mood });

        // The page works on: its next save names what is changed and nothing else.
        await moodOption(page, form, '2').click();
        const next = page.waitForResponse((response) => isDayPatch(response.request(), today));
        if (surface === 'calendar') {
          await page.locator(`${form} button[data-save-button]`).click();
        }
        expect((await next).status()).toBe(200);
        expect(await storedDay(page, today)).toMatchObject({ ...HIDEABLE, mood: 2 });
        await expect(page.locator(`${form} [name="notes"]`)).toHaveValue(HIDEABLE.notes);
      });
    }
  }

  for (const surface of ['dashboard', 'calendar'] as const) {
    for (const choice of ['mine', 'theirs'] as const) {
      test(`"${choice}" on the ${surface} keeps a symptom added and ticked elsewhere`, async ({ page }) => {
        const form = surface === 'dashboard' ? '[data-dashboard-save-form]' : '[data-day-editor-form]';
        await sendJSON(page, `/api/v1/days/${today}`, { mood: 3 });
        const editor = surface === 'calendar' ? await openCalendarDayEditor(page, today) : null;
        if (!editor) {
          await page.goto('/dashboard');
        }
        const own = page.locator(`${form} label.choice-option:has(input[name="symptom_ids"])`).first();
        const ownID = Number(await own.locator('[name="symptom_ids"]').getAttribute('value'));
        await expect(own).toBeVisible();

        const addedID = await tickNewSymptomElsewhere(page, today, 'Added elsewhere');
        const refused = page.waitForResponse((response) => isDayPatch(response.request(), today));
        await own.click();
        if (editor) {
          await attemptDayEditorSave(page, today, editor);
        }
        expect((await refused).status()).toBe(409);

        const choose = page.locator(`[data-day-conflict-choice="${choice}"]`);
        await expect(choose).toBeVisible();
        const settled = page.waitForResponse((response) =>
          choice === 'mine'
            ? isDayPatch(response.request(), today)
            : response.request().method() === 'GET' && response.ok()
        );
        await choose.click();
        expect((await settled).status()).toBe(200);

        const kept = choice === 'mine' ? [ownID, addedID] : [addedID];
        const stored = await storedDay(page, today);
        expect(stored).toMatchObject({ mood: 3 });
        expect([...(stored.symptom_ids as number[])].sort((a, b) => a - b)).toEqual(kept.sort((a, b) => a - b));
        await expect(page.locator(`${form} input[name="symptom_ids"][value="${addedID}"]`)).toBeChecked();
      });
    }
  }

  for (const surface of ['dashboard', 'calendar'] as const) {
    for (const conflict of [false, true]) {
      const way = conflict ? 'after "mine"' : 'in a plain save';
      test(`an archived symptom on the ${surface} keeps its tick beside a renamed one, ${way}`, async ({ page }) => {
        const form = surface === 'dashboard' ? '[data-dashboard-save-form]' : '[data-day-editor-form]';
        for (const name of ['Amber', 'Blue']) {
          await sendJSON(page, '/api/v1/symptoms', { name }, 'POST');
        }
        if (surface === 'calendar') {
          await openCalendarDayEditor(page, today);
        } else {
          await page.goto('/dashboard');
        }
        const openSections = () =>
          page.locator(form).evaluate((node) => {
            node.querySelectorAll('details').forEach((details) => {
              details.open = true;
            });
          });
        await openSections();
        const box = (name: string) => page.locator(`${form} input[data-symptom-name="${name}"]`);
        const amber = Number(await box('Amber').getAttribute('value'));
        const blue = Number(await box('Blue').getAttribute('value'));
        const save = async () => {
          if (surface === 'calendar') {
            await page.locator(`${form} button[data-save-button]`).click();
          }
        };
        const nextSave = () => page.waitForResponse((response) => isDayPatch(response.request(), today));

        await sendJSON(page, `/api/v1/symptoms/${amber}`, { name: 'Ochre' });
        await sendJSON(page, `/api/v1/symptoms/${amber}`, {}, 'DELETE');
        await sendJSON(page, `/api/v1/symptoms/${blue}`, {}, 'DELETE');
        const kept = conflict ? [blue, await tickNewSymptomElsewhere(page, today, 'Added elsewhere')] : [blue];

        let refused = nextSave();
        await box('Blue').locator('..').click();
        await box('Amber').locator('..').click();
        await save();
        expect((await refused).status()).toBe(409);
        if (conflict) {
          refused = nextSave();
          await page.locator('[data-day-conflict-choice="mine"]').click();
          expect((await refused).status()).toBe(409);
        }
        await expect(page.locator(`${form} [data-notice-key="daylog.save_symptom_renamed"]`)).toBeVisible();
        await expect(box('Amber')).not.toBeChecked();
        await expect(box('Blue')).toBeChecked();

        // A conflict choice folds the sections again.
        await openSections();
        const accepted = nextSave();
        await page.locator(`${form} [name="notes"]`).fill('saved after the refusal');
        await save();
        expect((await accepted).status()).toBe(200);
        const stored = await storedDay(page, today);
        expect(stored).toMatchObject({ notes: 'saved after the refusal' });
        expect([...(stored.symptom_ids as number[])].sort((a, b) => a - b)).toEqual(kept.sort((a, b) => a - b));
        await expect(box('Blue')).toBeChecked();
      });
    }
  }

  test('a day clears after the answer to an older save arrives last', async ({ page }) => {
    await showEveryField(page, true);
    await sendJSON(page, `/api/v1/days/${today}`, { bbt: 36.5, notes: 'written' });
    await page.goto('/dashboard');
    const form = page.locator('[data-dashboard-save-form]');
    await form.evaluate((node) => {
      node.querySelectorAll('details').forEach((details) => {
        details.open = true;
      });
    });
    const saves = await holdFirstSaveAnswer(page, today);

    await form.locator('[name="bbt"]').fill('36.61');
    await form.locator('[name="bbt"]').press('Enter');
    await expect.poll(() => saves.shown.length).toBe(1);
    await form.locator('[name="notes"]').fill('changed');
    // The journal keeps newer text back until the open save is answered. Only a
    // page going away sends it beside that save, and such a page can come back.
    await page.evaluate(() => window.dispatchEvent(new PageTransitionEvent('pagehide')));
    await expect.poll(() => saves.shown.length, { timeout: 15_000 }).toBe(2);
    await expect(form.locator('input[name="shown_day"]')).toHaveValue(at(saves.shown, 1));
    expect(saves.shown[0]).not.toBe(saves.shown[1]);
    await saves.releaseFirst();

    expect(await storedDay(page, today)).toMatchObject({ bbt: 36.61, notes: 'changed' });
    await page.locator('[data-dashboard-clear-button]').click();
    const cleared = page.waitForResponse((response) => response.request().method() === 'DELETE');
    await page.locator('#confirm-modal-accept').click();
    expect((await cleared).status()).toBeLessThan(400);
  });

  test('a day deletes in the calendar after the answer to a form closed since arrives', async ({ page }) => {
    await sendJSON(page, `/api/v1/days/${today}`, { mood: 3 });
    const first = await openCalendarDayEditor(page, today);
    const saves = await holdFirstSaveAnswer(page, today);
    await moodOption(page, '[data-day-editor-form]', '4').click();
    await attemptDayEditorSave(page, today, first);
    await expect.poll(() => saves.shown.length).toBe(1);

    await page.locator('[data-day-editor-cancel]').click();
    await page.locator(`[data-day-editor-open="${today}"]`).first().click();
    await expect(page.locator('[data-day-editor-form] input[name="mood"][value="4"]')).toBeChecked();
    await moodOption(page, '[data-day-editor-form]', '5').click();
    await attemptDayEditorSave(page, today, page.locator('[data-day-editor-form]'));
    await expect.poll(() => saves.shown.length).toBe(2);
    const shown = page.locator('[data-day-delete-form] input[name="shown_day"]');
    await expect(shown).toHaveValue(at(saves.shown, 1));
    expect(saves.shown[0]).not.toBe(saves.shown[1]);
    await saves.releaseFirst();

    expect(await storedDay(page, today)).toMatchObject({ mood: 5 });
    await page.locator('[data-day-delete-button]').click();
    const deleted = page.waitForResponse((response) => response.request().method() === 'DELETE');
    await page.locator('#confirm-modal-accept').click();
    expect((await deleted).status()).toBeLessThan(400);
  });

  test('five saves arriving after the sixth change nothing', async ({ page }) => {
    test.slow();
    const form = '[data-dashboard-save-form]';
    const notes = page.locator(`${form} [name="notes"]`);
    await sendJSON(page, `/api/v1/days/${today}`, { notes: 'before', mood: 3 });
    await page.goto('/dashboard');

    // Five requests stay on the way and the sixth is answered. It puts the opening
    // text back, so the base of the others is what is stored when they arrive.
    const sent: Request[] = [];
    await page.route(`**/api/v1/days/${today}*`, async (route) => {
      if (!isDayPatch(route.request(), today)) {
        await route.fallback();
        return;
      }
      sent.push(route.request());
      if (sent.length === 6) {
        await route.continue();
        return;
      }
      await route.abort('failed');
    });
    for (let save = 1; save <= 6; save += 1) {
      await notes.evaluate((field, value) => {
        (field as HTMLTextAreaElement).value = value;
        field.dispatchEvent(new Event('input', { bubbles: true }));
      }, save === 6 ? 'before' : `text ${save}`);
      await expect.poll(() => sent.length, { timeout: 15_000 }).toBe(save);
      await expect(page.locator('[data-dashboard-autosave-indicator]')).toHaveAttribute(
        'data-autosave-state',
        save === 6 ? 'saved' : 'error'
      );
    }
    expect(await storedDay(page, today)).toMatchObject({ notes: 'before' });

    for (const [index, late] of sent.slice(0, 5).entries()) {
      const response = await page.request.fetch(late.url(), {
        method: 'PATCH',
        headers: { ...apiOriginHeader(page), ...late.headers() },
        data: late.postData() ?? '',
      });
      expect(await storedDay(page, today), `after save ${index + 1}`).toMatchObject({ notes: 'before' });
      expect(response.status()).toBe(409);
    }
    await page.reload();
    await expect(notes).toHaveValue('before');
  });
});

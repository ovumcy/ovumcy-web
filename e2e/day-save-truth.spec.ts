import { expect, test, type Page, type Request } from './support/fixtures';
import { apiOriginHeader } from './support/auth-helpers';
import {
  attemptDayEditorSave,
  openCalendarDayEditor,
  registerAndOnboardWithStartDaysAgo,
  todayISOFromDashboard,
} from './support/stats-helpers';

/**
 * What the page says about a save is what the database holds: a conflict answered
 * on a page opened while Settings hid some fields keeps their stored values, and
 * a save that arrives long after later ones never puts its own value back.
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

async function sendJSON(page: Page, path: string, data: object): Promise<void> {
  const csrf = (await page.locator('meta[name="csrf-token"]').getAttribute('content')) ?? '';
  const response = await page.request.patch(path, {
    headers: { ...apiOriginHeader(page), 'X-CSRF-Token': csrf, 'Content-Type': 'application/json' },
    data,
  });
  expect(response.status(), `PATCH ${path}`).toBeLessThan(400);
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

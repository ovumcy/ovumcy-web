import { expect, test, type BrowserErrorWatcher, type Locator, type Page } from './support/fixtures';
import { apiOriginHeader, clickSignOut } from './support/auth-helpers';
import { acceptConfirmDialog, cancelConfirmDialog } from './support/confirm-dialog-helpers';
import { localeText } from './support/locale-helpers';
import { ensureNotesFieldVisible } from './support/note-helpers';
import {
  markCycleStartViaAPI,
  openCalendarDayEditor,
  registerAndOnboardWithStartDaysAgo,
  saveDayEditorForm,
  shiftISODate,
  todayISOFromDashboard,
} from './support/stats-helpers';

/**
 * A calendar day is written only by its Save button, so every way of leaving it
 * with unsaved edits asks first: in the page's own dialog where the page can see
 * the exit, in the browser's prompt for a reload, a close and the back button.
 */

const NOTE = 'typed and not saved';

interface OpenDay {
  day: string;
  other: string;
  notes: Locator;
}

/** Opens a past day for editing, in a month that also holds `other`. */
async function openDay(page: Page, prefix: string): Promise<OpenDay> {
  await registerAndOnboardWithStartDaysAgo(page, prefix, 40);
  const today = await todayISOFromDashboard(page);
  // The two days must share one month's grid, whatever today's date is.
  const day = [-3, -4, -5].map((step) => shiftISODate(today, step)).find((iso) => iso.slice(8) !== '01') as string;
  const other = shiftISODate(day, -1);
  const form = await openCalendarDayEditor(page, day);
  return { day, other, notes: await ensureNotesFieldVisible(form, '#calendar-notes') };
}

const dayButton = (page: Page, isoDate: string): Locator => page.locator(`#calendar-grid-panel button[data-day="${isoDate}"]`);

async function expectQuestion(page: Page): Promise<void> {
  await expect(page.locator('#confirm-modal')).toBeVisible();
  await expect(page.locator('#confirm-modal-message')).toHaveText(localeText('en', 'calendar.unsaved_prompt'));
  await expect(page.locator('#confirm-modal-accept')).toHaveText(localeText('en', 'settings.draft.leave'));
  await expect(page.locator('#confirm-modal-cancel')).toHaveText(localeText('en', 'settings.draft.stay'));
}

/**
 * Opening one day's form over another's: htmx carries the old notes field's
 * attributes over to the new one, the height the script gave it included, and
 * the policy refuses that attribute. The field sizes itself again.
 */
function allowCarriedOverFieldHeight(browserErrors: BrowserErrorWatcher): void {
  browserErrors.allow(
    /^console\.error: Applying inline style violates the following Content Security Policy directive 'style-src 'self''/,
    'htmx copies the autosized notes field\'s style attribute onto its replacement'
  );
}

/** Presses `exit`, stays, and proves that nothing on the page moved. */
async function stay(page: Page, open: OpenDay, exit: () => Promise<unknown>): Promise<void> {
  const url = page.url();
  const historyLength = await page.evaluate(() => window.history.length);
  await exit();
  await expectQuestion(page);
  await cancelConfirmDialog(page);
  await expect(open.notes).toHaveValue(NOTE);
  await expect(page.locator(`[data-day-editor-form][data-day-editor-date="${open.day}"]`)).toHaveCount(1);
  await expect(dayButton(page, open.day)).toHaveAttribute('aria-pressed', 'true');
  expect(page.url()).toBe(url);
  expect(await page.evaluate(() => window.history.length)).toBe(historyLength);
}

/** Collects the browser's own prompts and answers each one the same way. */
function answerBrowserPrompts(page: Page, leave: () => boolean): string[] {
  const prompts: string[] = [];
  page.on('dialog', (dialog) => {
    prompts.push(dialog.type());
    void (leave() ? dialog.accept() : dialog.dismiss());
  });
  return prompts;
}

async function storedNote(page: Page, isoDate: string): Promise<string> {
  const response = await page.request.get(`/api/v1/days/${isoDate}`, {
    headers: { Accept: 'application/json', ...apiOriginHeader(page) },
  });
  expect(response.ok(), `GET /api/v1/days/${isoDate} answers ${response.status()}`).toBe(true);
  return ((await response.json()) as { notes: string }).notes;
}

test.describe('leaving a calendar day with unsaved edits', () => {
  test('another day asks first, by mouse and by keyboard', async ({ browserErrors, page }) => {
    test.slow();
    allowCarriedOverFieldHeight(browserErrors);
    const open = await openDay(page, 'leave-other-day');
    await open.notes.fill(NOTE);

    await stay(page, open, () => dayButton(page, open.other).click());
    await stay(page, open, async () => {
      await dayButton(page, open.other).focus();
      await page.keyboard.press('Enter');
    });
    await expect(dayButton(page, open.other), 'staying returns focus to the control pressed').toBeFocused();

    await page.keyboard.press('Enter');
    await expectQuestion(page);
    await page.keyboard.press('Tab');
    await page.keyboard.press('Enter');
    await expect(dayButton(page, open.other)).toHaveAttribute('aria-pressed', 'true');
    await expect(page.locator(`[data-day-editor-form][data-day-editor-date="${open.day}"]`)).toHaveCount(0);
    await expect(page.locator('#confirm-modal')).toBeHidden();
    await expect(page).toHaveURL(new RegExp(`day=${open.other}`));
    expect(await storedNote(page, open.day), 'leaving saves nothing').toBe('');
  });

  for (const [name, selector, lands] of [
    ['the previous month', '[data-calendar-month-nav] a[href*="month="]', /\/calendar\?month=/],
    ['the today control', '[data-calendar-today]', /\/calendar$/],
    ['a link to another page', '[data-nav-link="insights"]:visible', /\/stats$/],
    ['the settings link', '[data-header-settings-link]', /\/settings/],
  ] as const) {
    test(`${name} asks once and then goes there`, async ({ page }) => {
      test.slow();
      const open = await openDay(page, 'leave-link');
      await open.notes.fill(NOTE);
      const prompts = answerBrowserPrompts(page, () => true);
      const link = page.locator(selector).first();
      const target = new URL((await link.getAttribute('href')) as string, page.url()).href;

      await stay(page, open, () => link.click());
      await link.click();
      await expectQuestion(page);
      await acceptConfirmDialog(page);
      await expect(page).toHaveURL(target);
      await expect(page).toHaveURL(lands);
      expect(prompts, 'the browser does not ask a second time').toEqual([]);
    });
  }

  test('sign-out asks about the day before its own question', async ({ page }) => {
    test.slow();
    const open = await openDay(page, 'leave-sign-out');
    await open.notes.fill(NOTE);
    const prompts = answerBrowserPrompts(page, () => true);

    await stay(page, open, () => clickSignOut(page));

    // Agreeing to leave and then calling the sign-out off keeps the text.
    await clickSignOut(page);
    await expectQuestion(page);
    await acceptConfirmDialog(page);
    await expect(page.locator('#confirm-modal-message')).toHaveText(localeText('en', 'auth.confirm_logout'));
    await cancelConfirmDialog(page);
    await expect(open.notes).toHaveValue(NOTE);

    await clickSignOut(page);
    await expectQuestion(page);
    await acceptConfirmDialog(page);
    await expect(page.locator('#confirm-modal-message')).toHaveText(localeText('en', 'auth.confirm_logout'));
    await acceptConfirmDialog(page);
    await expect(page).toHaveURL(/\/login/);
    expect(prompts).toEqual([]);
  });

  test('a reload and the back button between months raise the browser prompt', async ({ page }) => {
    test.slow();
    const open = await openDay(page, 'leave-back');
    await page.locator('[data-calendar-month-nav] a[href*="month="]').first().click();
    await expect(page).not.toHaveURL(new RegExp(`month=${open.day.slice(0, 7)}`));
    const earlier = page.url();
    const cell = page.locator('#calendar-grid-panel button[data-day]:not([disabled])').nth(10);
    const isoDate = (await cell.getAttribute('data-day')) as string;
    await cell.click();
    // A day with nothing recorded opens for editing at once.
    const form = page.locator(`[data-day-editor-form][data-day-editor-date="${isoDate}"]`);
    await expect(form).toBeVisible();
    const notes = await ensureNotesFieldVisible(form, '#calendar-notes');
    // The browser prompts only on a page the owner has typed into.
    await notes.click();
    await page.keyboard.type(NOTE);
    const url = page.url();
    expect(url).not.toBe(earlier);

    let leave = false;
    const prompts = answerBrowserPrompts(page, () => leave);
    await page.evaluate(() => window.location.reload());
    await expect.poll(() => prompts.length).toBe(1);
    await page.evaluate(() => window.history.back());
    await expect.poll(() => prompts.length).toBe(2);
    await expect(notes).toHaveValue(NOTE);
    expect(page.url()).toBe(url);

    leave = true;
    await page.evaluate(() => window.history.back());
    await expect(page).toHaveURL(new RegExp(`month=${open.day.slice(0, 7)}`));
    expect(prompts).toEqual(['beforeunload', 'beforeunload', 'beforeunload']);
  });

  test('closing the tab raises the browser prompt', async ({ page }) => {
    const open = await openDay(page, 'leave-close');
    await open.notes.click();
    await page.keyboard.type(NOTE);
    const prompts = answerBrowserPrompts(page, () => false);
    await page.close({ runBeforeUnload: true });
    await expect.poll(() => prompts).toEqual(['beforeunload']);
    await expect(open.notes).toHaveValue(NOTE);
  });

  test('nothing is asked of an untouched, a saved or a cancelled day', async ({ browserErrors, page }) => {
    test.slow();
    allowCarriedOverFieldHeight(browserErrors);
    const open = await openDay(page, 'leave-clean');
    const prompts = answerBrowserPrompts(page, () => true);

    await dayButton(page, open.other).click();
    await expect(dayButton(page, open.other)).toHaveAttribute('aria-pressed', 'true');
    await expect(page.locator('#confirm-modal')).toBeHidden();

    let form = await openCalendarDayEditor(page, open.day);
    await (await ensureNotesFieldVisible(form, '#calendar-notes')).fill('saved');
    await saveDayEditorForm(page, open.day, form);
    form = await openCalendarDayEditor(page, open.day);
    await (await ensureNotesFieldVisible(form, '#calendar-notes')).fill('dropped by Cancel');
    await page.locator('[data-day-editor-cancel]').click();
    await expect(page.locator(`[data-day-editor-open="${open.day}"]`).first()).toBeVisible();
    await expect(page.locator('#confirm-modal')).toBeHidden();
    await page.locator('[data-calendar-today]').click();
    await expect(page).toHaveURL(/\/calendar$/);

    expect(prompts).toEqual([]);
    expect(await storedNote(page, open.day)).toBe('saved');
  });

  test('a saved form still on screen is left without a question', async ({ page }) => {
    const open = await openDay(page, 'leave-saved');
    const prompts = answerBrowserPrompts(page, () => true);
    await open.notes.fill('saved');
    await page.locator('[data-day-editor-form] [data-save-button]').click();
    await expect(page.locator('#calendar-save-status .status-ok')).toBeVisible();
    await page.locator('[data-calendar-today]').click();
    await expect(page).toHaveURL(/\/calendar$/);
    expect(prompts).toEqual([]);
  });

  test('the reload after a mark is not questioned', async ({ page }) => {
    const open = await openDay(page, 'leave-mark');
    await open.notes.click();
    await page.keyboard.type(NOTE);
    const prompts = answerBrowserPrompts(page, () => true);
    const reloaded = page.waitForEvent('load');
    await page.locator('#day-editor [data-day-cycle-start-button]').click();
    await reloaded;
    expect(prompts).toEqual([]);
    expect(await storedNote(page, open.day)).toBe(NOTE);
  });

  test('on a phone the tab bar and another day ask, and the dialog fits', async ({ page }) => {
    test.slow();
    await page.setViewportSize({ width: 360, height: 740 });
    const open = await openDay(page, 'leave-phone');
    await open.notes.fill(NOTE);
    await stay(page, open, () => dayButton(page, open.other).click());

    await page.locator('.mobile-tabbar-link[data-nav-link="today"]').click();
    await expectQuestion(page);
    for (const id of ['#confirm-modal-cancel', '#confirm-modal-accept']) {
      await expect(page.locator(id)).toBeInViewport({ ratio: 1 });
    }
    await acceptConfirmDialog(page);
    await expect(page).toHaveURL(/\/dashboard/);
  });
});

test.describe('leaving the dashboard right after typing', () => {
  for (const failedFirst of [false, true]) {
    test(`keeps the text${failedFirst ? ' after a failed autosave' : ''}`, async ({ browserErrors, page }) => {
      test.slow();
      await registerAndOnboardWithStartDaysAgo(page, 'dash-leave', 40);
      const today = await todayISOFromDashboard(page);
      await markCycleStartViaAPI(page, shiftISODate(today, -3));
      await page.goto('/dashboard');
      const notes = await ensureNotesFieldVisible(page, '#today-notes');
      const prompts = answerBrowserPrompts(page, () => true);

      if (failedFirst) {
        browserErrors.allow(
          /^console\.error: Failed to load resource: the server responded with a status of 503/,
          'this test refuses the first autosave, and the browser logging that answer is the behaviour under test'
        );
        let refused = false;
        await page.route(`**/api/v1/days/${today}*`, async (route) => {
          if (route.request().method() === 'PATCH' && !refused) {
            refused = true;
            await route.fulfill({ status: 503, body: '' });
            return;
          }
          await route.fallback();
        });
        await notes.fill(NOTE);
        await expect(page.locator('[data-dashboard-autosave-indicator]')).toHaveAttribute('data-autosave-state', 'error');
      } else {
        await notes.fill(NOTE);
      }

      await page.locator('[data-nav-link="calendar"]:visible').first().click();
      if (failedFirst) {
        // The last word of the server was a refusal, so leaving asks; it still sends the text once more.
        await acceptConfirmDialog(page);
      }
      await expect(page).toHaveURL(/\/calendar/);
      await expect.poll(() => storedNote(page, today)).toBe(NOTE);
      // An edit not sent yet has no refusal to name in the page's own dialog: the browser asks.
      expect(prompts).toEqual(failedFirst ? [] : ['beforeunload']);
    });
  }
});

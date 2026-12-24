import { expect, test, type BrowserErrorWatcher, type Locator, type Page } from './support/fixtures';
import { apiOriginHeader } from './support/auth-helpers';
import { localeText } from './support/locale-helpers';
import { ensureNotesFieldVisible } from './support/note-helpers';
import {
  markCycleStartViaAPI,
  openCalendarDayEditor,
  registerAndOnboardWithStartDaysAgo,
  shiftISODate,
  todayISOFromDashboard,
} from './support/stats-helpers';

/**
 * Marking a cycle start answers with a full page reload. Edits typed into the
 * day form beside the mark are saved first, and the mark goes out only once
 * that save has succeeded.
 */

type DayWrite = 'save' | 'mark';
type Route = Parameters<Parameters<Page['route']>[1]>[0];

interface StoredDay {
  notes: string;
  is_period: boolean;
  cycle_start: boolean;
}

async function fetchDay(page: Page, isoDate: string): Promise<StoredDay> {
  const response = await page.request.get(`/api/v1/days/${isoDate}`, {
    headers: { Accept: 'application/json', ...apiOriginHeader(page) },
  });
  expect(response.ok(), `GET /api/v1/days/${isoDate} answers ${response.status()}`).toBe(true);
  return (await response.json()) as StoredDay;
}

/** The writes of one day in the order the page sent them. */
function recordDayWrites(page: Page, isoDate: string): DayWrite[] {
  const writes: DayWrite[] = [];
  page.on('request', (request) => {
    const path = new URL(request.url()).pathname;
    if (request.method() === 'PATCH' && path === `/api/v1/days/${isoDate}`) {
      writes.push('save');
    }
    if (request.method() === 'POST' && path === `/api/v1/days/${isoDate}/cycle-start`) {
      writes.push('mark');
    }
  });
  return writes;
}

async function routeDaySave(page: Page, isoDate: string, handle: (route: Route) => Promise<void>): Promise<void> {
  await page.route(`**/api/v1/days/${isoDate}`, async (route) => {
    if (route.request().method() !== 'PATCH') {
      await route.fallback();
      return;
    }
    await handle(route);
  });
}

function allowDroppedConnection(browserErrors: BrowserErrorWatcher): void {
  browserErrors.allow(
    /^console\.error: htmx: htmx:error: Failed to fetch/,
    'this test drops the day save, and htmx logging the dropped connection is the behaviour under test'
  );
}

const markButton = (page: Page): Locator => page.locator('#day-editor [data-day-cycle-start-button]');

/** Presses the mark, accepts every question it asks, and waits for the reload. */
async function markAndReload(page: Page, button: Locator, questions = 0): Promise<void> {
  const reloaded = page.waitForEvent('load');
  await button.click();
  for (let index = 0; index < questions; index += 1) {
    await expect(page.locator('#confirm-modal')).toBeVisible();
    await page.locator('#confirm-modal-accept').click();
  }
  await reloaded;
}

/** A page that has not reloaded still carries the flag set on it here. */
async function flagPage(page: Page): Promise<void> {
  await page.evaluate(() => {
    document.documentElement.dataset.sameDocument = 'true';
  });
}

async function expectSamePage(page: Page): Promise<void> {
  await expect(page.locator('html')).toHaveAttribute('data-same-document', 'true');
}

test.describe('marking a cycle start keeps the edits typed beside it', () => {
  test('the calendar saves the typed note first, then marks', async ({ page }) => {
    test.slow();
    await registerAndOnboardWithStartDaysAgo(page, 'mark-keeps-note', 40);
    const day = shiftISODate(await todayISOFromDashboard(page), -5);
    const note = 'typed and never saved';

    const form = await openCalendarDayEditor(page, day);
    await (await ensureNotesFieldVisible(form, '#calendar-notes')).fill(note);
    const writes = recordDayWrites(page, day);
    await markAndReload(page, markButton(page));

    const stored = await fetchDay(page, day);
    expect(stored.notes, 'the note is stored').toBe(note);
    expect(stored.cycle_start, 'the day is marked').toBe(true);
    expect(writes, 'the save goes out before the mark').toEqual(['save', 'mark']);
    await expect(page.locator('#day-editor')).toContainText(note);
  });

  test('without edits the calendar sends the mark alone', async ({ page }) => {
    await registerAndOnboardWithStartDaysAgo(page, 'mark-no-edits', 40);
    const day = shiftISODate(await todayISOFromDashboard(page), -5);

    await openCalendarDayEditor(page, day);
    const writes = recordDayWrites(page, day);
    await markAndReload(page, markButton(page));

    expect((await fetchDay(page, day)).cycle_start, 'the day is marked').toBe(true);
    expect(writes, 'nothing but the mark is sent').toEqual(['mark']);
  });

  test('a declined replace question saves nothing and keeps the text', async ({ page }) => {
    await registerAndOnboardWithStartDaysAgo(page, 'mark-declined', 40);
    const day = shiftISODate(await todayISOFromDashboard(page), -5);
    await markCycleStartViaAPI(page, shiftISODate(day, -1));

    const form = await openCalendarDayEditor(page, day);
    const notes = await ensureNotesFieldVisible(form, '#calendar-notes');
    await notes.fill('still thinking');
    const writes = recordDayWrites(page, day);
    await flagPage(page);
    await markButton(page).click();
    await expect(page.locator('#confirm-modal')).toBeVisible();
    await page.locator('#confirm-modal-cancel').click();

    await expect(notes).toHaveValue('still thinking');
    await expectSamePage(page);
    expect(writes).toEqual([]);
  });

  test('a save that does not get through holds the mark until it does', async ({ browserErrors, page }) => {
    test.slow();
    await registerAndOnboardWithStartDaysAgo(page, 'mark-save-dropped', 40);
    const day = shiftISODate(await todayISOFromDashboard(page), -5);
    const note = 'typed while offline';
    allowDroppedConnection(browserErrors);
    let online = false;
    await routeDaySave(page, day, (route) => (online ? route.continue() : route.abort('failed')));

    const form = await openCalendarDayEditor(page, day);
    const notes = await ensureNotesFieldVisible(form, '#calendar-notes');
    await notes.fill(note);
    const writes = recordDayWrites(page, day);
    await flagPage(page);
    await markButton(page).click();

    await expect(page.locator('#calendar-save-status [data-day-save-failed]')).toBeVisible();
    await expect(notes).toHaveValue(note);
    await expectSamePage(page);
    expect(writes, 'the mark waits for the save').toEqual(['save']);

    online = true;
    await markAndReload(page, markButton(page));
    const stored = await fetchDay(page, day);
    expect(stored.notes).toBe(note);
    expect(stored.cycle_start).toBe(true);
    expect(writes).toEqual(['save', 'save', 'mark']);
  });

  test('a mark pressed while Save is still on the wire waits for it', async ({ page }) => {
    await registerAndOnboardWithStartDaysAgo(page, 'mark-save-running', 40);
    const day = shiftISODate(await todayISOFromDashboard(page), -5);
    let release = (): void => {};
    const released = new Promise<void>((resolve) => {
      release = resolve;
    });
    await routeDaySave(page, day, async (route) => {
      await released;
      await route.continue();
    });

    const form = await openCalendarDayEditor(page, day);
    await (await ensureNotesFieldVisible(form, '#calendar-notes')).fill('saved by hand');
    const writes = recordDayWrites(page, day);
    await form.locator('button[data-save-button]').click();
    await expect(form.locator('button[data-save-button]')).toBeDisabled();
    const reloaded = page.waitForEvent('load');
    await markButton(page).click();
    expect(writes, 'the mark waits').toEqual(['save']);
    release();
    await reloaded;

    const stored = await fetchDay(page, day);
    expect(stored.notes).toBe('saved by hand');
    expect(stored.cycle_start).toBe(true);
    expect(writes).toEqual(['save', 'mark']);
  });

  test('a note changed in another tab is asked about, and the mark is not sent', async ({ page }) => {
    test.slow();
    await registerAndOnboardWithStartDaysAgo(page, 'mark-save-conflict', 40);
    const day = shiftISODate(await todayISOFromDashboard(page), -5);

    const form = await openCalendarDayEditor(page, day);
    const notes = await ensureNotesFieldVisible(form, '#calendar-notes');
    const csrf = (await page.locator('meta[name="csrf-token"]').getAttribute('content')) ?? '';
    const elsewhere = await page.request.patch(`/api/v1/days/${day}`, {
      headers: { ...apiOriginHeader(page), 'X-CSRF-Token': csrf },
      form: { notes: 'from the other tab', base_notes: '' },
    });
    expect(elsewhere.ok(), `the other tab's save answers ${elsewhere.status()}`).toBe(true);

    await notes.fill('from this tab');
    const writes = recordDayWrites(page, day);
    await flagPage(page);
    await markButton(page).click();

    await expect(page.locator('#calendar-save-status [data-day-conflict-choice="mine"]')).toBeVisible();
    await expect(notes).toHaveValue('from this tab');
    await expectSamePage(page);
    expect(writes).toEqual(['save']);
    const stored = await fetchDay(page, day);
    expect(stored.notes, 'the other tab keeps its note').toBe('from the other tab');
    expect(stored.cycle_start, 'the day is not marked').toBe(false);
  });

  test('a save that changes which start is replaced asks once more and keeps the text', async ({ page }) => {
    test.slow();
    await registerAndOnboardWithStartDaysAgo(page, 'mark-save-moves-list', 40);
    const day = shiftISODate(await todayISOFromDashboard(page), -20);
    const later = shiftISODate(day, 7);
    const note = 'first day of bleeding';
    await markCycleStartViaAPI(page, later);

    const form = await openCalendarDayEditor(page, day);
    await expect(page.locator('#day-editor [data-cycle-start-policy]')).toHaveAttribute(
      'data-cycle-start-conflict',
      'false'
    );
    // The period this ticks is filled forward to near the later start, so the
    // two days end in one period and the mark now has a start to replace.
    await form.locator('input[name="is_period"]').check();
    await (await ensureNotesFieldVisible(form, '#calendar-notes')).fill(note);
    const writes = recordDayWrites(page, day);
    await markAndReload(page, markButton(page));

    await expect(page.getByText(localeText('en', 'cycle start replace required'), { exact: true })).toBeVisible();
    let stored = await fetchDay(page, day);
    expect(stored.notes, 'the text is saved before the refusal').toBe(note);
    expect(stored.cycle_start, 'the refused mark changes nothing').toBe(false);
    expect((await fetchDay(page, later)).cycle_start, 'the later start is kept').toBe(true);

    await markAndReload(page, markButton(page), 1);
    stored = await fetchDay(page, day);
    expect(stored.cycle_start, 'the current answer is accepted').toBe(true);
    expect(stored.notes).toBe(note);
    expect((await fetchDay(page, later)).cycle_start, 'the named start is replaced').toBe(false);
    expect(writes, 'one save, two marks').toEqual(['save', 'mark', 'mark']);
  });
});

test.describe('marking today on the dashboard keeps the edits typed beside it', () => {
  const dashboardMark = (page: Page): Locator => page.locator('[data-dashboard-cycle-start-button]');

  async function openDashboardNote(page: Page): Promise<Locator> {
    await page.goto('/dashboard');
    return ensureNotesFieldVisible(page.locator('[data-dashboard-save-form]'), '#today-notes');
  }

  test('text typed right before the mark is stored and shown after it', async ({ page }) => {
    await registerAndOnboardWithStartDaysAgo(page, 'mark-dash-typed', 40);
    const today = await todayISOFromDashboard(page);
    const notes = await openDashboardNote(page);
    const writes = recordDayWrites(page, today);

    await notes.fill('typed right before');
    await markAndReload(page, dashboardMark(page));

    await expect(page.locator('#today-notes')).toHaveValue('typed right before');
    const stored = await fetchDay(page, today);
    expect(stored.notes).toBe('typed right before');
    expect(stored.cycle_start).toBe(true);
    expect(writes).toEqual(['save', 'mark']);
  });

  test('text typed while an autosave is running is stored before the mark', async ({ page }) => {
    test.slow();
    await registerAndOnboardWithStartDaysAgo(page, 'mark-dash-running', 40);
    const today = await todayISOFromDashboard(page);
    const notes = await openDashboardNote(page);
    let release = (): void => {};
    const released = new Promise<void>((resolve) => {
      release = resolve;
    });
    let started = (): void => {};
    const firstSave = new Promise<void>((resolve) => {
      started = resolve;
    });
    await routeDaySave(page, today, async (route) => {
      started();
      await released;
      await route.continue();
    });
    const writes = recordDayWrites(page, today);

    await notes.fill('first');
    await firstSave;
    await notes.fill('first, then more');
    const reloaded = page.waitForEvent('load');
    await dashboardMark(page).click();
    release();
    await reloaded;

    await expect(page.locator('#today-notes')).toHaveValue('first, then more');
    expect((await fetchDay(page, today)).notes).toBe('first, then more');
    expect(writes).toEqual(['save', 'save', 'mark']);
  });

  test('an autosave that failed holds the mark and keeps the text on screen', async ({ browserErrors, page }) => {
    test.slow();
    await registerAndOnboardWithStartDaysAgo(page, 'mark-dash-failed', 40);
    const today = await todayISOFromDashboard(page);
    const notes = await openDashboardNote(page);
    allowDroppedConnection(browserErrors);
    let online = false;
    await routeDaySave(page, today, (route) => (online ? route.continue() : route.abort('failed')));
    const writes = recordDayWrites(page, today);

    await notes.fill('typed while offline');
    const notice = page.locator('#save-status [data-day-save-failed]');
    await expect(notice).toBeVisible();
    await flagPage(page);
    const triedAgain = page.waitForRequest((request) => request.method() === 'PATCH');
    await dashboardMark(page).click();
    await triedAgain;

    await expect(notice).toBeVisible();
    await expect(notes).toHaveValue('typed while offline');
    await expectSamePage(page);
    expect(writes, 'no mark while the text is unsaved').toEqual(['save', 'save']);

    online = true;
    await markAndReload(page, dashboardMark(page));
    await expect(page.locator('#today-notes')).toHaveValue('typed while offline');
    expect((await fetchDay(page, today)).cycle_start).toBe(true);
  });

  test('text typed right before a goal switch is stored and shown after it', async ({ page }) => {
    await registerAndOnboardWithStartDaysAgo(page, 'goal-dash-typed', 40);
    const today = await todayISOFromDashboard(page);
    const notes = await openDashboardNote(page);
    await notes.fill('typed before the switch');

    await page.locator('[data-usage-goal-chip]').click();
    const choice = page.locator('[data-usage-goal-choice]').first();
    const goal = (await choice.getAttribute('data-usage-goal-choice')) ?? '';
    const reloaded = page.waitForEvent('load');
    await choice.click();
    await reloaded;

    await expect(page.locator('#today-notes')).toHaveValue('typed before the switch');
    expect((await fetchDay(page, today)).notes).toBe('typed before the switch');
    await expect(page.locator('[data-dashboard-editor]')).toHaveAttribute('data-usage-goal', goal);
  });
});

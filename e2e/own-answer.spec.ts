import { expect, test, type Page } from './support/fixtures';
import { pinDashboardClock } from './support/dashboard-helpers';
import { ensureNotesFieldVisible } from './support/note-helpers';
import {
  attemptDayEditorSave,
  openCalendarDayEditor,
  registerAndOnboardWithStartDaysAgo,
  todayISOFromDashboard,
} from './support/stats-helpers';

/**
 * A proxy's sign-in page that arrives from Ovumcy's own address with status 200 is
 * not an answer to a save: the page says so, keeps the entry, and stores it once
 * Ovumcy answers again.
 */

async function answerDaySavesWithASignInPage(page: Page): Promise<() => Promise<void>> {
  const days = /\/api\/v1\/days\//;
  await page.route(days, async (route) => {
    if (route.request().method() === 'GET') {
      await route.fallback();
      return;
    }
    await route.fulfill({
      status: 200,
      contentType: 'text/html; charset=utf-8',
      body: '<!doctype html><title>Sign in</title><h1>Proxy sign-in</h1>',
    });
  });
  return () => page.unroute(days);
}

test('a calendar save answered by a proxy page keeps the entry and is saved by the retry', async ({
  page,
  browserErrors,
}) => {
  test.slow();
  browserErrors.allow(
    /^console\.error: htmx: htmx:error: the answer is not Ovumcy's/,
    'this test answers the save with a page that is not Ovumcy\'s, which htmx logs as a failed request'
  );
  await registerAndOnboardWithStartDaysAgo(page, 'own-answer-calendar', 10);
  const today = await todayISOFromDashboard(page);
  const form = await openCalendarDayEditor(page, today);
  const notes = await ensureNotesFieldVisible(form, '#calendar-notes');
  await notes.fill('kept behind the proxy');

  const ovumcyAnswersAgain = await answerDaySavesWithASignInPage(page);
  await attemptDayEditorSave(page, today, form);
  const notice = page.locator('#calendar-save-status [data-day-save-failed]');
  await expect(notice).toBeVisible();
  await expect(page.getByText('Proxy sign-in')).toHaveCount(0);
  await expect(notes).toHaveValue('kept behind the proxy');

  await ovumcyAnswersAgain();
  const stored = page.waitForResponse(
    (response) => response.request().method() === 'PATCH' && response.url().includes(`/api/v1/days/${today}`)
  );
  await notice.getByRole('button').click();
  expect((await stored).headers()['x-ovumcy-answer']).toBe('1');
  await page.goto('/dashboard');
  await expect(page.locator('#today-notes')).toHaveValue('kept behind the proxy');
});

test('the dashboard keeps an entry a proxy page answered, and asks before leaving with one unsent', async ({ page }) => {
  test.slow();
  await registerAndOnboardWithStartDaysAgo(page, 'own-answer-dashboard', 10);
  await pinDashboardClock(page);
  await todayISOFromDashboard(page);
  const dialogs: string[] = [];
  page.on('dialog', (dialog) => {
    dialogs.push(dialog.type());
    void dialog.accept();
  });
  const notes = await ensureNotesFieldVisible(page, '#today-notes');

  const ovumcyAnswersAgain = await answerDaySavesWithASignInPage(page);
  await notes.fill('kept behind the proxy');
  const notice = page.locator('#save-status [data-day-save-failed]');
  await expect(notice).toBeVisible();
  await expect(page.locator('[data-dashboard-autosave-indicator]')).not.toHaveAttribute('data-autosave-state', 'saved');

  await ovumcyAnswersAgain();
  await notice.getByRole('button').click();
  await expect(page.locator('[data-dashboard-autosave-indicator]')).toHaveAttribute('data-autosave-state', 'saved');
  await page.reload();
  expect(dialogs, 'a saved entry asks nothing').toEqual([]);

  const reopened = await ensureNotesFieldVisible(page, '#today-notes');
  await expect(reopened).toHaveValue('kept behind the proxy');
  await reopened.fill('typed just before leaving');
  await page.reload();
  expect(dialogs, 'an entry not sent yet asks').toEqual(['beforeunload']);
  await expect
    .poll(async () => {
      await page.goto('/dashboard');
      return page.locator('#today-notes').inputValue();
    })
    .toBe('typed just before leaving');
});

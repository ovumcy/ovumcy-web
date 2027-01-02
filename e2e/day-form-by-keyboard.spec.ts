import { expect, test, type Page } from './support/fixtures';
import {
  completeOnboardingIfPresent,
  continueFromRecoveryCode,
  createCredentials,
  expectInlineRegisterRecoveryStep,
  registerOwnerViaUI,
} from './support/auth-helpers';
import { acceptConfirmDialog } from './support/confirm-dialog-helpers';
import { pinDashboardClock, saveDashboardEntry } from './support/dashboard-helpers';
import { ensureNotesFieldVisible } from './support/note-helpers';
import { enableBBTTracking, openCalendarDayEditor, todayISOFromDashboard } from './support/stats-helpers';
import { setRequestTimezoneFromBrowser } from './support/timezone-helpers';

// The day's two forms, worked with keys: where the focus is once "Undo" has
// taken itself away, and what an impossible temperature sends.

async function registerOwnerOnDashboard(page: Page, prefix: string): Promise<void> {
  await registerOwnerViaUI(page, createCredentials(prefix));
  await expectInlineRegisterRecoveryStep(page);
  await continueFromRecoveryCode(page);
  await completeOnboardingIfPresent(page);
  await setRequestTimezoneFromBrowser(page);
  await pinDashboardClock(page);
  await page.goto('/dashboard');
}

/** Every write of a day the page sends from now on, as method and temperature. */
function dayWrites(page: Page): string[] {
  const writes: string[] = [];
  page.on('request', (request) => {
    if (request.method() !== 'GET' && request.url().includes('/api/v1/days/')) {
      writes.push(`${request.method()} ${new URLSearchParams(request.postData() ?? '').get('bbt')}`);
    }
  });
  return writes;
}

test.describe('Day forms by keyboard', () => {
  test('journal: Undo leaves the focus in the line it stood in', async ({ page }) => {
    await registerOwnerOnDashboard(page, 'undo-focus');
    const indicator = page.locator('[data-dashboard-autosave-indicator]');
    const undo = indicator.locator('[data-dashboard-autosave-undo]');
    const notes = page.locator('#today-notes');

    await saveDashboardEntry(page, async () => {
      await ensureNotesFieldVisible(page, '#today-notes');
      await notes.fill('kept');
    });
    await saveDashboardEntry(page, async () => {
      await notes.fill('taken back');
    });
    await undo.press('Enter');
    await expect(undo).toHaveCount(0);
    await expect(notes).toHaveValue('kept');
    await expect(indicator).toHaveAttribute('data-autosave-state', 'saved');
    await expect(indicator.locator('.dashboard-autosave-message')).toBeFocused();
  });

  test('journal: undoing the first entry of the day keeps the place across the reload', async ({ page }) => {
    await registerOwnerOnDashboard(page, 'undo-focus-empty');
    const form = page.locator('[data-dashboard-save-form]');
    await page.locator('[data-dashboard-clear-button]').click();
    await acceptConfirmDialog(page);
    await expect(form).toHaveAttribute('data-today-entry-exists', 'false');

    await saveDashboardEntry(page, async () => {
      await ensureNotesFieldVisible(page, '#today-notes');
      await page.locator('#today-notes').fill('first');
    });
    const reloaded = page.waitForEvent('load');
    await page.locator('[data-dashboard-autosave-undo]').press('Enter');
    await reloaded;
    await expect(page.locator('#today-notes')).toHaveValue('');
    await expect(page.locator('#dashboard-journal-title')).toBeFocused();
  });

  test('an impossible temperature is sent from neither form', async ({ page }) => {
    await registerOwnerOnDashboard(page, 'impossible-temperature');
    const today = await todayISOFromDashboard(page);
    await enableBBTTracking(page);

    const form = await openCalendarDayEditor(page, today);
    const writes = dayWrites(page);
    const field = form.locator('#calendar-bbt');
    const save = form.locator('button[data-save-button]');
    await field.fill('99');
    await field.press('Enter');
    await expect(field).toHaveAttribute('aria-invalid', 'true');
    await field.fill('12');
    await save.press('Enter');
    await expect(field).toHaveAttribute('aria-invalid', 'true');
    // Sent while the number is still being typed: no event has judged it yet.
    await field.evaluate((node: HTMLInputElement) => {
      node.focus();
      node.value = '99';
      node.dispatchEvent(new Event('input', { bubbles: true }));
      node.form?.requestSubmit();
    });
    await expect(field).toHaveAttribute('aria-invalid', 'true');
    await expect(field).toHaveValue('99');

    // The next write that leaves is the corrected one, so none was on its way.
    await field.fill('36.6');
    const corrected = page.waitForResponse(
      (response) => response.request().method() === 'PATCH' && response.url().includes(`/api/v1/days/${today}`)
    );
    await field.press('Enter');
    expect((await corrected).ok()).toBeTruthy();
    expect(writes).toEqual(['PATCH 36.6']);
  });
});

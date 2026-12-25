import { expect, test, type Page } from './support/fixtures';
import { acceptConfirmDialog } from './support/confirm-dialog-helpers';
import { ensureNotesFieldVisible } from './support/note-helpers';
import {
  openCalendarDayEditor,
  registerAndOnboardWithStartDaysAgo,
  todayISOFromDashboard,
} from './support/stats-helpers';

/**
 * A page left open while the day is written elsewhere cannot remove or rewrite
 * what it never showed. The second tab stands for the other device.
 */

const NOTE_ELSEWHERE = 'written elsewhere';
const FORM = '[data-dashboard-save-form]';

const moodInput = (page: Page, value: string) => page.locator(`${FORM} input[name="mood"][value="${value}"]`);

async function chooseMood(page: Page, value: string): Promise<void> {
  await page.locator(`${FORM} label[data-mood-option]`).filter({ has: page.locator(`input[value="${value}"]`) }).click();
}

async function expectSaved(page: Page): Promise<void> {
  await expect(page.locator('[data-dashboard-autosave-indicator]')).toHaveAttribute('data-autosave-state', 'saved');
}

async function typeNote(page: Page, text: string): Promise<void> {
  const notes = await ensureNotesFieldVisible(page.locator(FORM), 'textarea[name="notes"]');
  await notes.fill(text);
  await notes.blur();
}

async function writeNoteElsewhere(page: Page): Promise<Page> {
  const other = await page.context().newPage();
  await other.goto('/dashboard');
  await typeNote(other, NOTE_ELSEWHERE);
  await expectSaved(other);
  return other;
}

async function expectNoteKept(other: Page): Promise<void> {
  await other.reload();
  await expect(other.locator(`${FORM} textarea[name="notes"]`)).toHaveValue(NOTE_ELSEWHERE);
}

test.describe('an outdated day page', () => {
  test.beforeEach(async ({ page }) => {
    await registerAndOnboardWithStartDaysAgo(page, 'outdated-day', 40);
    await page.goto('/dashboard');
  });

  test('cannot clear the day, and Undo puts the typed values back', async ({ page }) => {
    await chooseMood(page, '4');
    await expectSaved(page);
    const other = await writeNoteElsewhere(page);

    await page.locator('[data-dashboard-autosave-undo]').click();
    await expect(page.locator('#save-status')).toContainText(/changed|reload/i);
    await expect(moodInput(page, '4')).toBeChecked();
    await expectNoteKept(other);
  });

  test('cannot delete the day with "Clear"', async ({ page }) => {
    await chooseMood(page, '4');
    await expectSaved(page);
    await page.reload();
    const other = await writeNoteElsewhere(page);

    const refused = page.waitForResponse((response) => response.request().method() === 'DELETE');
    await page.locator('[data-dashboard-clear-button]').click();
    await acceptConfirmDialog(page);
    expect((await refused).status()).toBe(409);
    await expectNoteKept(other);
  });

  test('cannot delete the day from the calendar panel', async ({ page }) => {
    const today = await todayISOFromDashboard(page);
    await chooseMood(page, '4');
    await expectSaved(page);
    await openCalendarDayEditor(page, today);
    const other = await writeNoteElsewhere(page);

    const refused = page.waitForResponse((response) => response.request().method() === 'DELETE');
    await page.locator(`[data-day-delete-form][data-day-delete-date="${today}"] [data-day-delete-button]`).click();
    await acceptConfirmDialog(page);
    expect((await refused).status()).toBe(409);
    await expectNoteKept(other);
  });

  for (const choice of ['mine', 'theirs'] as const) {
    test(`keeps the other change after the owner takes "${choice}"`, async ({ page }) => {
      const other = await page.context().newPage();
      await other.goto('/dashboard');
      await chooseMood(other, '2');
      await expectSaved(other);
      await typeNote(other, NOTE_ELSEWHERE);
      await expectSaved(other);

      await chooseMood(page, '5');
      await page.locator(`[data-day-conflict-choice="${choice}"]`).click();
      await expect(moodInput(page, choice === 'mine' ? '5' : '2')).toBeChecked();
      await expect(page.locator(`${FORM} textarea[name="notes"]`)).toHaveValue(NOTE_ELSEWHERE);

      // The page now shows the stored day, so its own "Undo" or next save is accepted.
      if (choice === 'mine') {
        await expectSaved(page);
      }
      await other.reload();
      await expect(moodInput(other, choice === 'mine' ? '5' : '2')).toBeChecked();
      await expectNoteKept(other);
    });
  }
});

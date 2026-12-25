import { expect, test, type Page } from './support/fixtures';
import {
  continueFromRecoveryCode,
  createCredentials,
  readRecoveryCode,
  registerOwnerViaUI,
} from './support/auth-helpers';
import { acceptConfirmDialog, cancelConfirmDialog } from './support/confirm-dialog-helpers';
import { fillDateField } from './support/date-field-helpers';
import { saveSettingsLanguage } from './support/language-helpers';
import { localeText } from './support/locale-helpers';
import { openSettingsSection } from './support/settings-section-helpers';
import { registerAndOnboardWithStartDaysAgo, shiftISODate } from './support/stats-helpers';

/**
 * The export dates, the onboarding answers and Settings text under a language
 * switched in another tab: each asks before it is lost, and only then.
 */

const insights = (page: Page) => page.locator('[data-nav-link="insights"]:visible').first();
const dialog = (page: Page) => page.locator('#confirm-modal');

/** Counts the browser's own prompts and answers them: stay, or leave. */
function browserPrompts(page: Page, answer: { leave: boolean }): () => number {
  let prompts = 0;
  page.on('dialog', (prompt) => {
    prompts += 1;
    void (answer.leave ? prompt.accept() : prompt.dismiss());
  });
  return () => prompts;
}

const reload = (page: Page): Promise<void> => page.evaluate(() => void window.location.reload());

test.describe('chosen export dates', () => {
  test('ask before a link and a reload, and not once they were exported', async ({ page }) => {
    test.slow();
    await registerAndOnboardWithStartDaysAgo(page, 'rest-export', 40);
    const answer = { leave: false };
    const prompts = browserPrompts(page, answer);
    await openSettingsSection(page, 'settings-data');
    const from = page.locator('#export-from');
    const rendered = await from.inputValue();
    const chosen = shiftISODate(rendered, 1);

    // The "all" preset is what the page rendered: nothing to lose.
    await page.locator('[data-export-preset="all"]').click();
    await insights(page).click();
    await expect(page).toHaveURL(/\/stats/);
    await page.goto('/settings');
    await openSettingsSection(page, 'settings-data');

    await fillDateField(from, chosen);
    await insights(page).click();
    await expect(dialog(page)).toContainText(localeText('en', 'settings.draft.unsaved_prompt'));
    await cancelConfirmDialog(page);
    await expect(from).toHaveValue(chosen);

    await reload(page);
    await expect.poll(prompts).toBe(1);
    await expect(from).toHaveValue(chosen);

    const download = page.waitForEvent('download');
    await page.locator('[data-export-action][data-export-type="csv"]').first().click();
    await download;
    await insights(page).click();
    await expect(page).toHaveURL(/\/stats/);
    expect(prompts()).toBe(1);
  });
});

test.describe('onboarding answers that were not sent', () => {
  async function openOnboarding(page: Page, prefix: string): Promise<void> {
    await registerOwnerViaUI(page, createCredentials(prefix));
    await readRecoveryCode(page);
    await continueFromRecoveryCode(page);
    await page.waitForURL(/onboarding/);
  }

  const privacy = (page: Page) => page.locator('a[href^="/privacy"]');
  const logo = (page: Page) => page.locator('a.brand-mark');
  const signOut = (page: Page) => page.locator('[data-footer-sign-out] button[type="submit"]');

  test('an untouched page asks nothing', async ({ page }) => {
    await openOnboarding(page, 'rest-onb-clean');
    const prompts = browserPrompts(page, { leave: true });
    await page.reload();
    await logo(page).click();
    await expect(page).toHaveURL(/\/onboarding/);
    await privacy(page).click();
    await expect(page).toHaveURL(/\/privacy/);
    expect(prompts()).toBe(0);
  });

  test('a chosen date asks over the privacy link, the logo, sign-out and a reload', async ({ page }) => {
    test.slow();
    await openOnboarding(page, 'rest-onb-date');
    const answer = { leave: false };
    const prompts = browserPrompts(page, answer);
    await page.locator('[data-onboarding-shortcut="yesterday"]').click();
    const field = page.locator('#last-period-start');
    const date = await field.inputValue();

    for (const link of [privacy(page), logo(page)]) {
      await link.click();
      await expect(dialog(page)).toContainText(localeText('en', 'settings.draft.unsaved_prompt'));
      await cancelConfirmDialog(page);
      await expect(field).toHaveValue(date);
    }

    // Both questions of the sign-out: calling off the second keeps the answer.
    await signOut(page).click();
    await acceptConfirmDialog(page);
    await expect(dialog(page)).toContainText(localeText('en', 'auth.confirm_logout'));
    await cancelConfirmDialog(page);
    await expect(field).toHaveValue(date);

    await reload(page);
    await expect.poll(prompts).toBe(1);
    await expect(field).toHaveValue(date);

    await privacy(page).click();
    await acceptConfirmDialog(page);
    await expect(page).toHaveURL(/\/privacy/);
    expect(prompts(), 'the browser does not ask a second time').toBe(1);
  });

  test('a sent step asks nothing, a changed second step asks, finishing does not', async ({ page }) => {
    test.slow();
    await openOnboarding(page, 'rest-onb-steps');
    const prompts = browserPrompts(page, { leave: true });
    await page.locator('[data-onboarding-shortcut="yesterday"]').click();
    await page.locator('[data-onboarding-step1-submit]').click();
    await expect(page.locator('[data-onboarding-panel="2"]')).toBeVisible();
    await page.reload();
    expect(prompts(), 'the first step is stored').toBe(0);
    await expect(page.locator('[data-onboarding-panel="2"]')).toBeVisible();
    await page.locator('[data-range-step="1"][data-range-step-target="cycle-length"]').click();
    await privacy(page).click();
    await expect(dialog(page)).toContainText(localeText('en', 'settings.draft.unsaved_prompt'));
    await cancelConfirmDialog(page);

    await page.locator('[data-onboarding-step2-submit]').click();
    await expect(page).toHaveURL(/\/dashboard/);
    expect(prompts()).toBe(0);
  });
});

test.describe('the language switched in another tab', () => {
  test('typed Settings text raises the browser prompt instead of going with the reload', async ({ page, context }) => {
    test.slow();
    await registerAndOnboardWithStartDaysAgo(page, 'rest-language', 40);
    await page.goto('/settings');
    const answer = { leave: false };
    const prompts = browserPrompts(page, answer);
    const other = await context.newPage();
    await other.goto('/settings');
    await saveSettingsLanguage(other, 'de');

    await openSettingsSection(page, 'settings-account');
    const name = page.locator('input[name="display_name"]');
    await name.fill('Typed name');
    await openSettingsSection(page, 'settings-symptoms');
    const symptom = page.locator('[data-symptom-create-form] input[name="name"]');
    await symptom.fill('Cramps at night');
    await page.locator('[data-symptom-create-form] button[type="submit"]').click();

    await expect.poll(prompts).toBe(1);
    await expect(name).toHaveValue('Typed name');
    await expect(page.locator('html')).toHaveAttribute('lang', 'en');
  });

  test('a language change agreed to on this page is not asked about twice', async ({ page }) => {
    test.slow();
    await registerAndOnboardWithStartDaysAgo(page, 'rest-lang-own', 40);
    await page.goto('/settings');
    const prompts = browserPrompts(page, { leave: false });
    await openSettingsSection(page, 'settings-account');
    await page.locator('input[name="display_name"]').fill('Typed name');

    await openSettingsSection(page, 'settings-interface');
    const form = page.locator('[data-settings-interface-form]');
    await form.locator('[data-settings-interface-language-option="de"]').click();
    await form.locator('button[type="submit"]').click();
    await acceptConfirmDialog(page);

    await expect(page.locator('html')).toHaveAttribute('lang', 'de');
    expect(prompts()).toBe(0);
  });

  test('a save that carries the only typed text reloads without a question', async ({ page, context }) => {
    test.slow();
    await registerAndOnboardWithStartDaysAgo(page, 'rest-lang-sent', 40);
    await page.goto('/settings');
    const prompts = browserPrompts(page, { leave: false });
    const other = await context.newPage();
    await other.goto('/settings');
    await saveSettingsLanguage(other, 'de');

    await openSettingsSection(page, 'settings-account');
    const name = page.locator('input[name="display_name"]');
    await name.fill('Saved name');
    await name.press('Enter');

    await expect(page.locator('html')).toHaveAttribute('lang', 'de');
    await expect(name).toHaveValue('Saved name');
    expect(prompts()).toBe(0);
  });
});

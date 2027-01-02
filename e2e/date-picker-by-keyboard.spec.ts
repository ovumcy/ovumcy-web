import { expect, test, type Page } from './support/fixtures';
import {
  completeOnboardingIfPresent,
  continueFromRecoveryCode,
  createCredentials,
  expectInlineRegisterRecoveryStep,
  registerOwnerViaUI,
} from './support/auth-helpers';
import { localeText } from './support/locale-helpers';
import { openSettingsSection } from './support/settings-section-helpers';

// The two date pickers, worked with keys by a person who does not see them: what
// opens, where the focus goes, which month and which day it is.

async function registerUpToOnboarding(page: Page, prefix: string): Promise<void> {
  await registerOwnerViaUI(page, createCredentials(prefix));
  await expectInlineRegisterRecoveryStep(page);
  await continueFromRecoveryCode(page);
}

function spokenName(isoDate: string): string {
  const [year, month, day] = isoDate.split('-').map(Number) as [number, number, number];
  return new Intl.DateTimeFormat('en-US', {
    weekday: 'long',
    day: 'numeric',
    month: 'long',
    year: 'numeric',
  }).format(new Date(year, month - 1, day));
}

test.describe('Date pickers by keyboard', () => {
  test('export: the picker takes the focus, names its days and gives the focus back', async ({ page }) => {
    await registerUpToOnboarding(page, 'picker-export');
    await completeOnboardingIfPresent(page);
    await openSettingsSection(page, 'settings-data');

    const openName = localeText('en', 'settings.export_open_calendar');
    const from = page.getByRole('button', { name: `${openName} ${localeText('en', 'settings.export_from')}` });
    const to = page.getByRole('button', { name: `${openName} ${localeText('en', 'settings.export_to')}` });
    await expect(from).toBeVisible();
    await expect(to).toHaveAttribute('aria-expanded', 'false');

    await to.press('Enter');
    await expect(to).toHaveAttribute('aria-expanded', 'true');
    const panel = page.locator('[data-export-calendar-panel]');
    // Not the name of the field beside it, which is a group too.
    await expect(panel).toHaveRole('group');
    await expect(panel).toHaveAccessibleName(`${openName} ${localeText('en', 'settings.export_to')}`);
    const chosen = panel.getByRole('button', {
      name: spokenName(await page.locator('#export-to').inputValue()),
      pressed: true,
    });
    await expect(chosen).toBeFocused();

    await page.keyboard.press('Escape');
    await expect(panel).toBeHidden();
    await expect(to).toBeFocused();
    await expect(to).toHaveAttribute('aria-expanded', 'false');

    await to.press('Enter');
    const title = page.locator('[data-export-calendar-title-toggle]');
    const month = (await page.locator('[data-export-calendar-title]').textContent()) ?? '';
    await expect(title).toHaveAccessibleName(`${month} ${localeText('en', 'settings.export_jump_title')}`);
    await title.press('Enter');
    await expect(title).toHaveAttribute('aria-expanded', 'true');
    await expect(page.locator('[data-export-calendar-year]')).toBeFocused();
    await page.keyboard.press('Enter');
    await expect(title).toBeFocused();
    await expect(title).toHaveAttribute('aria-expanded', 'false');

    const day = panel.locator('button[aria-pressed="true"]');
    await day.press('Enter');
    await expect(panel).toBeHidden();
    await expect(to).toBeFocused();
  });

  test('onboarding: another month is announced', async ({ page }) => {
    await registerUpToOnboarding(page, 'picker-onboarding');
    const title = page.locator('[data-onboarding-month-title]');
    await expect(title).toHaveAttribute('aria-live', 'polite');
    const before = (await title.textContent()) ?? '';
    await page.locator('[data-onboarding-month-prev]').press('Enter');
    await expect(title).not.toHaveText(before);
  });
});

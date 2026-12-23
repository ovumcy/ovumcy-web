import { expect, test, type Page } from './support/fixtures';
import {
  clickSignOut,
  completeOnboardingIfPresent,
  continueFromRecoveryCode,
  createCredentials,
  expectInlineRegisterRecoveryStep,
  readRecoveryCode,
  registerOwnerViaUI,
} from './support/auth-helpers';
import { acceptConfirmDialog, cancelConfirmDialog } from './support/confirm-dialog-helpers';
import { localeText, SUPPORTED_LOCALES } from './support/locale-helpers';
import { assertNoHorizontalOverflow } from './support/mobile-layout-helpers';
import { openSettingsSection } from './support/settings-section-helpers';
import { pickInterfaceLanguage, saveInterfaceSettingsForm } from './support/settings-interface-helpers';

/** Sign-out on every signed-in page (ASVS V7.4.4, WEB-657). */
const PAGES = ['/dashboard', '/calendar', '/stats', '/settings'] as const;
const WIDTHS = [320, 390, 640, 768, 1024, 1360] as const;

async function registerOwner(page: Page, prefix: string): Promise<void> {
  await registerOwnerViaUI(page, createCredentials(prefix));
  await expectInlineRegisterRecoveryStep(page);
}

async function reachDashboard(page: Page): Promise<void> {
  await readRecoveryCode(page);
  await continueFromRecoveryCode(page);
  await completeOnboardingIfPresent(page);
  await page.goto('/dashboard');
  await expect(page).toHaveURL(/\/dashboard$/);
}

test.describe('Sign-out on every signed-in page', () => {
  test('stands beside the header tools in every language and width', async ({ page }) => {
    test.setTimeout(180_000);
    await registerOwner(page, 'sign-out-layout');
    await reachDashboard(page);

    for (const locale of SUPPORTED_LOCALES) {
      await page.setViewportSize({ width: 1360, height: 800 });
      await openSettingsSection(page, 'settings-interface');
      if ((await page.locator('html').getAttribute('lang')) !== locale) {
        await pickInterfaceLanguage(page, locale);
        await saveInterfaceSettingsForm(page, { expectSuccessFlash: true });
      }

      for (const path of PAGES) {
        await page.goto(path);
        const button = page.locator('[data-header-sign-out] button[type="submit"]');
        await expect(button).toHaveAccessibleName(localeText(locale, 'nav.logout'));

        for (const width of WIDTHS) {
          await page.setViewportSize({ width, height: 800 });
          const where = `${locale} ${path} at ${width}px`;
          await expect(button, where).toBeInViewport({ ratio: 1 });
          const box = (await button.boundingBox())!;
          const theme = (await page.locator('[data-theme-toggle]').boundingBox())!;
          expect(Math.min(box.width, box.height), `${where}: tap target`).toBeGreaterThanOrEqual(43.9);
          expect(Math.abs(box.y - theme.y), `${where}: one row with the theme switch`).toBeLessThan(1);
          expect(box.x - theme.x - theme.width, `${where}: clear of the theme switch`).toBeGreaterThanOrEqual(4);
          await assertNoHorizontalOverflow(page);
        }
      }
    }
  });

  test('asks first on a 320px phone, then ends the session', async ({ page }) => {
    await registerOwner(page, 'sign-out-phone');
    await reachDashboard(page);
    await page.setViewportSize({ width: 320, height: 700 });

    for (const path of PAGES) {
      await page.goto(path);
      await clickSignOut(page);
      await cancelConfirmDialog(page);
      await page.reload();
      expect(new URL(page.url()).pathname, 'a dismissed sign-out keeps the session').toBe(path);
    }

    await page.goto('/stats');
    await clickSignOut(page);
    await acceptConfirmDialog(page);
    await expect(page).toHaveURL(/\/login$/);
    await page.goto('/dashboard');
    await expect(page).toHaveURL(/\/login$/);
  });

  test('is in the footer of a page without navigation', async ({ page }) => {
    await page.setViewportSize({ width: 320, height: 700 });
    await registerOwner(page, 'sign-out-footer');
    const signOut = page.locator('[data-footer-sign-out] button[type="submit"]');
    await expect(signOut).toBeVisible();
    await assertNoHorizontalOverflow(page);

    await readRecoveryCode(page);
    await continueFromRecoveryCode(page);
    await expect(page).toHaveURL(/\/onboarding/);
    await assertNoHorizontalOverflow(page);
    await signOut.click();
    await acceptConfirmDialog(page);
    await expect(page).toHaveURL(/\/login$/);
  });
});

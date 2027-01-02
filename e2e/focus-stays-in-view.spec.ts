import { expect, test, type Locator, type Page } from './support/fixtures';
import {
  completeOnboardingIfPresent,
  continueFromRecoveryCode,
  createCredentials,
  expectInlineRegisterRecoveryStep,
  registerOwnerViaUI,
} from './support/auth-helpers';
import { checkStyledControl } from './support/form-helpers';
import { openSettingsSection, revealSettingsSection } from './support/settings-section-helpers';

// A person who works by keyboard alone has one place on the page: the focus. It
// must stay in sight on the way back up, and survive the press of a button that
// switches itself off.

async function registerUpToRecovery(page: Page, prefix: string): Promise<void> {
  await registerOwnerViaUI(page, createCredentials(prefix));
  await expectInlineRegisterRecoveryStep(page);
}

/** Walks back up from the page's last stop and names every stop that lies under the sticky bars. */
async function stopsUnderTheChrome(page: Page, steps: number): Promise<string[]> {
  const hidden: string[] = [];
  await page.evaluate(() => {
    window.scrollTo(0, document.documentElement.scrollHeight);
    const stops = Array.from(
      document.querySelectorAll<HTMLElement>('main a[href], main button, main input, main summary, footer a[href]')
    ).filter((node) => node.offsetParent !== null && !node.hasAttribute('disabled') && node.tabIndex >= 0);
    stops.at(-1)?.focus();
  });
  for (let step = 0; step < steps; step += 1) {
    await page.keyboard.press('Shift+Tab');
    const found = await page.evaluate(() => {
      const active = document.activeElement as HTMLElement | null;
      if (!active || !active.closest('main') || active.closest('[data-settings-section-nav]')) {
        return '';
      }
      const bars = ['.paper-header', '[data-settings-section-nav]']
        .map((selector) => document.querySelector<HTMLElement>(selector))
        // The index is a bar only where it lies across the page.
        .filter((bar) => bar && getComputedStyle(bar).position === 'sticky' && bar.offsetWidth > innerWidth / 2)
        .map((bar) => (bar as HTMLElement).getBoundingClientRect())
        .filter((bar) => bar.top < innerHeight / 2);
      const top = active.getBoundingClientRect().top;
      return bars.some((bar) => top < bar.bottom - 1)
        ? `${active.tagName} ${(active.textContent || active.getAttribute('name') || '').trim().slice(0, 40)}`
        : '';
    });
    if (found) {
      hidden.push(found);
    }
  }
  return hidden;
}

async function expectInertButFocused(page: Page, button: Locator): Promise<void> {
  await expect(button).toBeFocused();
  await expect(button).toHaveAttribute('aria-disabled', 'true');
  // Once the focus has gone, it is off like any other.
  await page.keyboard.press('Tab');
  await expect(button).toHaveJSProperty('disabled', true);
}

test.describe('The focus stays in view', () => {
  test('going back up, no control hides under the sticky bars', async ({ page }) => {
    await registerUpToRecovery(page, 'focus-chrome');
    await continueFromRecoveryCode(page);
    await completeOnboardingIfPresent(page);

    for (const [path, width, height] of [
      ['/settings#settings-tracking', 1280, 600],
      ['/dashboard', 375, 667],
      ['/settings', 800, 700],
    ] as const) {
      await page.setViewportSize({ width, height });
      await page.goto(path);
      expect.soft(await stopsUnderTheChrome(page, 40), `${path} at ${width}x${height}`).toEqual([]);

      // The bars are in view already: a control inside one moves nothing.
      const moved = await page.evaluate(async () => {
        const controls = document.querySelectorAll<HTMLElement>(
          '.paper-header a, .paper-header button, [data-settings-section-nav] a'
        );
        const frame = () => new Promise((resolve) => requestAnimationFrame(() => requestAnimationFrame(resolve)));
        const names: string[] = [];
        for (const control of controls) {
          window.scrollTo(0, 300);
          await frame();
          const before = window.scrollY;
          control.focus();
          await frame();
          if (window.scrollY !== before) {
            names.push(control.textContent?.trim() || control.getAttribute('aria-label') || control.tagName);
          }
        }
        return names;
      });
      expect.soft(moved, `focus inside the bars of ${path} at ${width}x${height}`).toEqual([]);
    }
  });

  test('a button that switches itself off keeps the focus', async ({ page }) => {
    await page.addInitScript(() => {
      // What a browser does on a page served without https.
      Object.defineProperty(navigator, 'clipboard', { value: undefined });
    });
    await registerUpToRecovery(page, 'focus-buttons');

    const copy = page.locator('[data-recovery-action="copy"]');
    await copy.press('Enter');
    await expect.soft(copy, 'copying a code').toBeFocused();
    await continueFromRecoveryCode(page);

    const previousMonth = page.locator('[data-onboarding-month-prev]');
    await previousMonth.focus();
    for (let month = 0; month < 30; month += 1) {
      if ((await previousMonth.getAttribute('aria-disabled')) === 'true' || (await previousMonth.isDisabled())) {
        break;
      }
      await page.keyboard.press('Enter');
    }
    const title = page.locator('[data-onboarding-month-title]');
    const lastTitle = await title.textContent();
    await page.keyboard.press('Enter');
    await expect(title).toHaveText(lastTitle ?? '');
    await expectInertButFocused(page, previousMonth);

    await completeOnboardingIfPresent(page);

    await openSettingsSection(page, 'settings-cycle');
    const length = page.locator('#settings-cycle-length');
    const discard = page.locator('[data-settings-cycle-discard]');
    await length.press('ArrowRight');
    await discard.press('Enter');
    await expectInertButFocused(page, discard);

    await length.press('ArrowRight');
    const save = page.locator('[data-settings-cycle-save]');
    await save.press('Enter');
    await expect(page.locator('#settings-cycle-status .status-ok')).toBeVisible();
    await expectInertButFocused(page, save);

    // An edit switches it on again.
    await length.press('ArrowLeft');
    await expect(save).toBeEnabled();
    await expect(save).toHaveAttribute('aria-disabled', 'false');
    await save.press('Enter');
    await expect(page.locator('#settings-cycle-status .status-ok')).toBeVisible();

    await revealSettingsSection(page, 'settings-tracking');
    await checkStyledControl(page.locator('#settings-tracking input[name="track_lh_test"]'));
    const discardTracking = page.locator('[data-settings-tracking-discard]');
    await discardTracking.press('Enter');
    await expectInertButFocused(page, discardTracking);

    await revealSettingsSection(page, 'settings-data');
    const exportCSV = page.locator('[data-export-endpoint="/api/v1/exports/csv"]');
    const download = page.waitForEvent('download');
    await exportCSV.press('Enter');
    await download;
    await expect(exportCSV).toHaveAttribute('aria-disabled', 'false');
    await expect(exportCSV, 'after an export').toBeFocused();
  });
});

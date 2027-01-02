import { expect, test, type Locator, type Page } from './support/fixtures';
import {
  completeOnboardingIfPresent,
  continueFromRecoveryCode,
  createCredentials,
  expectInlineRegisterRecoveryStep,
  registerOwnerViaUI,
} from './support/auth-helpers';
import { localeText } from './support/locale-helpers';
import { openSettingsSection } from './support/settings-section-helpers';

// What a field says about its own refusal, what a control is called, and
// whether a page still fits when its text is enlarged.

async function registerUpToRecovery(page: Page, prefix: string): Promise<void> {
  await registerOwnerViaUI(page, createCredentials(prefix));
  await expectInlineRegisterRecoveryStep(page);
}

async function expectRefused(field: Locator, reason: string): Promise<void> {
  await expect.soft(field).toBeFocused();
  await expect.soft(field).toHaveAttribute('aria-invalid', 'true');
  await expect.soft(field).toHaveAccessibleDescription(reason);
}

/**
 * Faults of naming that one look at the markup of a page finds: a choice whose
 * group has no name, and a reference to an element that is not there. It does
 * not see whether a name is a good one, whether anything is announced, nor what
 * a screen reader makes of it.
 */
async function namingFaults(page: Page): Promise<{ radios: number; faults: string[] }> {
  return page.evaluate(() => {
    const textOf = (ids: string | null): string =>
      (ids ?? '')
        .split(/\s+/)
        .map((id) => (id ? (document.getElementById(id)?.textContent ?? '') : ''))
        .join(' ')
        .trim();
    const faults = new Set<string>();
    const radios = document.querySelectorAll<HTMLInputElement>('input[type="radio"]');
    for (const radio of radios) {
      const group = radio.closest('fieldset, [role="radiogroup"]');
      const name =
        textOf(group?.getAttribute('aria-labelledby') ?? null) ||
        group?.getAttribute('aria-label')?.trim() ||
        group?.querySelector(':scope > legend')?.textContent?.trim();
      if (!name) {
        faults.add(`the choice "${radio.name}" has no question`);
      }
    }
    for (const attribute of ['aria-labelledby', 'aria-describedby', 'aria-controls']) {
      for (const node of document.querySelectorAll(`[${attribute}]`)) {
        for (const id of (node.getAttribute(attribute) ?? '').split(/\s+/)) {
          if (id && !document.getElementById(id)) {
            faults.add(`${attribute}="${id}" points at nothing`);
          }
        }
      }
    }
    return { radios: radios.length, faults: [...faults] };
  });
}

async function expectFitsWithLargeText(page: Page): Promise<void> {
  await page.setViewportSize({ width: 320, height: 700 });
  await page.evaluate(() => {
    document.documentElement.style.fontSize = '200%';
  });
  await expect
    .soft(page.locator('html'), page.url())
    .toHaveJSProperty('scrollWidth', await page.evaluate(() => document.documentElement.clientWidth));
}

test.describe('Refusals and names', () => {
  test('a field refused in the page says so itself', async ({ page }) => {
    await page.goto('/login');
    const email = page.locator('#login-email');
    await page.locator('#login-password').fill('not-empty-password');
    await page.locator('#login-form button[type="submit"]').click();
    await expectRefused(email, localeText('en', 'validation.required'));
    await page.keyboard.type('a');
    await expect.soft(email).not.toHaveAttribute('aria-invalid');
    await expect.soft(email).not.toHaveAttribute('aria-describedby');

    await registerUpToRecovery(page, 'refusal-fields');
    // It is announced as unavailable, but it can be pressed.
    await page.locator('[data-recovery-code-submit]').press('Enter');
    await expectRefused(page.locator('#recovery-code-saved'), 'Check this box to continue.');
    await continueFromRecoveryCode(page);
    await completeOnboardingIfPresent(page);

    await openSettingsSection(page, 'settings-symptoms');
    const name = page.locator('#settings-new-symptom-name');
    const add = page.locator('[data-symptom-create-form] button[type="submit"]');
    await name.fill('Listening');
    await add.press('Enter');
    await expect(page.locator('[data-symptom-row-error], [data-custom-symptom-row]').first()).toBeVisible();
    await expect.soft(name, 'after an addition').toBeFocused();
    await name.fill('Listening');
    await add.press('Enter');
    await expect(page.locator('[data-symptom-create-error]')).toBeVisible();
    await expectRefused(name, localeText('en', 'settings.symptoms.error.duplicate_name'));
  });

  test('every page names its choices, its references and its password buttons', async ({ page }) => {
    await registerUpToRecovery(page, 'refusal-names');
    await continueFromRecoveryCode(page);
    const onboarding = await namingFaults(page);
    expect.soft(onboarding.faults, 'onboarding').toEqual([]);
    expect(onboarding.radios, 'the walk sees the choices').toBeGreaterThan(0);
    await completeOnboardingIfPresent(page);

    for (const path of ['/dashboard', '/calendar', '/stats', '/settings', '/settings/2fa', '/privacy']) {
      await page.goto(path);
      expect.soft((await namingFaults(page)).faults, path).toEqual([]);
    }

    await openSettingsSection(page, 'settings-account');
    const show = localeText('en', 'auth.show_password');
    for (const id of ['settings-current-password', 'settings-new-password', 'settings-confirm-password']) {
      const label = (await page.locator(`label[for="${id}"]`).textContent())?.trim() ?? '';
      const button = page.locator(`#${id} + [data-password-toggle]`);
      await expect.soft(button).toHaveAccessibleName(`${show} ${label}`);
    }
    const first = page.locator('#settings-current-password + [data-password-toggle]');
    await first.press('Enter');
    await expect.soft(first).toHaveAccessibleName(new RegExp(`^${localeText('en', 'auth.hide_password')} .`));
  });

  test('two-factor setup and the privacy page fit 320px at 200% text', async ({ page, browser, baseURL }) => {
    await registerUpToRecovery(page, 'refusal-narrow');
    await continueFromRecoveryCode(page);
    await completeOnboardingIfPresent(page);
    await page.goto('/settings/2fa');
    await expect(page.locator('#settings-2fa-code')).toBeVisible();
    await expectFitsWithLargeText(page);

    for (const language of ['de', 'ru']) {
      const visitor = await browser.newContext({ locale: language, ...(baseURL ? { baseURL } : {}) });
      const privacy = await visitor.newPage();
      await privacy.goto('/privacy');
      await expect(privacy.locator('html')).toHaveAttribute('lang', language);
      await expectFitsWithLargeText(privacy);
      await visitor.close();
    }
  });
});

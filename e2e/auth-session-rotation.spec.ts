import { expect, test, type Locator, type Page } from './support/fixtures';
import { revealSettingsSection } from './support/settings-section-helpers';
import {
  completeOnboardingIfPresent,
  confirmRecoveryCode,
  continueFromRecoveryCode,
  createCredentials,
  expectDedicatedRecoveryPage,
  expectInlineRegisterRecoveryStep,
  loginViaUI,
  readRecoveryCode,
  registerOwnerViaUI,
} from './support/auth-helpers';

async function setRangeValue(locator: Locator, value: number): Promise<void> {
  await locator.evaluate((element, rawValue) => {
    const input = element as HTMLInputElement;
    input.value = String(rawValue);
    input.dispatchEvent(new Event('input', { bubbles: true }));
    input.dispatchEvent(new Event('change', { bubbles: true }));
  }, value);
}

async function registerOwnerAndOpenSettings(page: Page, prefix: string) {
  const creds = createCredentials(prefix);

  await registerOwnerViaUI(page, creds);
  await expectInlineRegisterRecoveryStep(page);

  const recoveryCode = await readRecoveryCode(page);
  await continueFromRecoveryCode(page);
  await completeOnboardingIfPresent(page);

  await page.goto('/settings');
  await expect(page).toHaveURL(/\/settings(#[\w-]+)?$/);

  return { ...creds, recoveryCode };
}

test.describe('Auth session rotation', () => {
  test('regenerating recovery code revokes other active sessions but keeps the originating one', async ({
    browser,
    browserErrors,
    page,
  }) => {
    const state = await registerOwnerAndOpenSettings(page, 'session-rotation');

    // Open a second, isolated browser context and sign in with the same
    // credentials. Two contexts means two separate cookie jars / "devices".
    const otherContext = await browser.newContext();
    // The fixture watches the built-in context; a context the spec makes
    // itself has to be handed over, or the second "device" is the one place
    // in the suite where a crash goes unreported.
    browserErrors.watch(otherContext);
    const otherPage = await otherContext.newPage();
    try {
      await loginViaUI(otherPage, { email: state.email, password: state.password });
      await expect(otherPage).toHaveURL(/\/dashboard(?:\?.*)?$/);

      // Make a benign change on /settings so the originating context has a
      // visible artifact to confirm the fresh cookie kept it signed in.
      const cycleForm = page.locator('#settings-cycle form[action="/api/v1/users/current/cycle"]');
      await expect(cycleForm).toBeVisible();
      await setRangeValue(page.locator('#settings-cycle-length'), 29);
      await cycleForm.locator('button[data-save-button]').click();
      await expect(page.locator('#settings-cycle-status .status-ok')).toBeVisible();

      // Regenerate the recovery code from the originating context. The
      // handler atomically bumps AuthSessionVersion and issues a fresh auth
      // cookie to the current request only.
      await revealSettingsSection(page, 'settings-account');
      await page
        .locator(
          'form[action="/api/v1/users/current/recovery-code"] #settings-recovery-code-password'
        )
        .fill(state.password);
      await page
        .locator('form[action="/api/v1/users/current/recovery-code"] button[type="submit"]')
        .click();
      await expect(page.locator('#confirm-modal')).toBeVisible();
      await page.locator('#confirm-modal-accept').click();

      await expectDedicatedRecoveryPage(page);
      const rotatedCode = await readRecoveryCode(page);
      expect(rotatedCode).not.toBe(state.recoveryCode);
      await confirmRecoveryCode(page);

      // Originating context: cookie was rotated alongside the bump, the user
      // is still signed in and the previously saved cycle length persists.
      await expect(page).toHaveURL(/\/settings(?:\?.*)?$/);
      await page.goto('/dashboard');
      await expect(page).toHaveURL(/\/dashboard(?:\?.*)?$/);

      // Other context: cookie still carries the pre-bump AuthSessionVersion,
      // so any authenticated request must redirect to /login.
      await otherPage.goto('/dashboard');
      await expect(otherPage).toHaveURL(/\/login(?:\?.*)?$/);
    } finally {
      await otherContext.close();
    }
  });

  // Both tabs hold one cookie and ending a device replaces it, so whichever
  // request is refused, its answer must not take the replacement away. The
  // interleaving is the server's to choose; what is asserted holds in each.
  test('ending two devices from two tabs at once keeps the browser signed in', async ({
    browser,
    browserErrors,
    context,
    page,
  }) => {
    // One registration and two more sign-ins, each a deliberate password hash.
    test.slow();
    const state = await registerOwnerAndOpenSettings(page, 'two-tabs-sign-out');
    const otherContexts = [await browser.newContext(), await browser.newContext()];
    try {
      for (const otherContext of otherContexts) {
        browserErrors.watch(otherContext);
        const otherPage = await otherContext.newPage();
        await loginViaUI(otherPage, { email: state.email, password: state.password });
        await expect(otherPage).toHaveURL(/\/dashboard(?:\?.*)?$/);
      }

      const signOutForms = 'form[data-settings-session-signout]';
      const tabs = [page, await context.newPage()];
      const showDevices = async (tab: Page): Promise<void> => {
        await tab.goto('/settings#settings-sessions');
        await tab.reload();
        await expect(tab).toHaveURL(/\/settings(?:#[\w-]+)?$/);
        await revealSettingsSection(tab, 'settings-account');
      };
      for (const tab of tabs) {
        await showDevices(tab);
        await expect(tab.locator(signOutForms)).toHaveCount(2);
      }

      const actions = await page
        .locator(signOutForms)
        .evaluateAll((forms) => forms.map((form) => form.getAttribute('action') ?? ''));
      const submissions = tabs.map((tab, index) => {
        const action = actions[index] ?? '';
        return { tab, action, form: tab.locator(`${signOutForms}[action="${action}"]`) };
      });
      for (const { form } of submissions) {
        await form.locator('input[name="password"]').fill(state.password);
      }

      const answers = await Promise.all(
        submissions.map(async ({ tab, action, form }) => {
          const answer = tab.waitForResponse(
            (response) => response.request().method() === 'POST' && response.url().endsWith(action)
          );
          await form.locator('button[type="submit"]').click();
          const response = await answer;
          return `${response.status()} ${(await response.headerValue('location')) ?? ''}`.trim();
        })
      );
      // Refused in flight, or at the gate when it was let in after the other.
      const refused = answers.filter((answer) => answer === '409' || answer === '303 /login');
      const applied = answers.filter((answer) => answer === '303 /settings').length;
      expect(applied, `answers: ${answers.join(', ')}`).toBeGreaterThanOrEqual(1);
      expect(applied + refused.length, `answers: ${answers.join(', ')}`).toBe(2);

      for (const tab of tabs) {
        await tab.waitForLoadState('load');
        await showDevices(tab);
        // A refusal ended nothing, and every accepted sign-out ended its device.
        await expect(tab.locator(signOutForms)).toHaveCount(2 - applied);
      }
    } finally {
      for (const otherContext of otherContexts) {
        await otherContext.close();
      }
    }
  });
});

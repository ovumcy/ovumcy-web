import { expect, test, type Page } from './support/fixtures';
import {
  clickSignOut,
  completeOnboardingIfPresent,
  continueFromRecoveryCode,
  createCredentials,
  expectInlineRegisterRecoveryStep,
  loginViaUI,
  registerOwnerViaUI,
} from './support/auth-helpers';
import { switchPublicLanguage } from './support/language-helpers';

/** Where an address must never be: the URL, either storage, or a readable cookie. */
async function expectEmailNowhereKept(page: Page, email: string): Promise<void> {
  const local = email.split('@')[0]!;
  expect(page.url()).not.toContain(local);
  const kept = await page.evaluate(() =>
    JSON.stringify([{ ...window.localStorage }, { ...window.sessionStorage }, document.cookie])
  );
  expect(kept).not.toContain(local);
}

test.describe('the typed email on the signed-out pages', () => {
  test('a refused sign-in gives it back, a language change keeps it, a reload does not', async ({ page }) => {
    const credentials = createCredentials('typed-email-refused');

    await loginViaUI(page, credentials);
    await expect(page.locator('#auth-server-error')).toBeVisible();
    await expect(page.locator('#login-email')).toHaveValue(credentials.email);
    await expect(page.locator('#login-password')).toHaveValue('');
    await expectEmailNowhereKept(page, credentials.email);

    await switchPublicLanguage(page, 'de');
    await expect(page.locator('#login-email')).toHaveValue(credentials.email);
    await expectEmailNowhereKept(page, credentials.email);

    await page.reload();
    await expect(page.locator('#login-email')).toHaveValue('');
  });

  test('a language change keeps an email typed and not yet sent, and no password', async ({ page }) => {
    const credentials = createCredentials('typed-email-unsent');

    for (const [path, field, password] of [
      ['/register', '#register-email', '#register-password'],
      ['/forgot-password', '#forgot-email', null],
    ] as const) {
      await page.goto(path);
      await page.locator(field).fill(credentials.email);
      if (password) {
        await page.locator(password).fill(credentials.password);
      }
      await switchPublicLanguage(page, path === '/register' ? 'de' : 'en');
      await expect(page.locator(field)).toHaveValue(credentials.email);
      if (password) {
        await expect(page.locator(password)).toHaveValue('');
      }
      await expectEmailNowhereKept(page, credentials.email);
    }
  });

  test('after a sign-in and a sign-out, Back shows the address to nobody', async ({ page }) => {
    const credentials = createCredentials('typed-email-shared');
    await registerOwnerViaUI(page, credentials);
    await expectInlineRegisterRecoveryStep(page);
    await continueFromRecoveryCode(page);
    await completeOnboardingIfPresent(page);
    await clickSignOut(page);
    await page.locator('#confirm-modal-accept').click();
    await expect(page).toHaveURL(/\/login$/);

    await loginViaUI(page, { ...credentials, password: 'WrongPass1' });
    await expect(page.locator('#login-email')).toHaveValue(credentials.email);
    await loginViaUI(page, credentials);
    await expect(page).toHaveURL(/\/dashboard/);
    await clickSignOut(page);
    await page.locator('#confirm-modal-accept').click();
    await expect(page).toHaveURL(/\/login$/);
    await expect(page.locator('#login-email')).toHaveValue('');

    for (let step = 0; step < 3; step += 1) {
      await page.goBack();
      await expect(page).toHaveURL(/\/login(#|$)/);
      await expect(page.locator('#login-email')).toHaveValue('');
      expect(await page.content()).not.toContain(credentials.email);
    }
  });
});

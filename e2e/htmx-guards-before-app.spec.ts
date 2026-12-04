import { expect, test, type Page, type Request } from './support/fixtures';
import {
  completeOnboardingIfPresent,
  continueFromRecoveryCode,
  createCredentials,
  expectInlineRegisterRecoveryStep,
  registerOwnerViaUI,
} from './support/auth-helpers';

// WEB-597: htmx 4 initialises from a setTimeout once its deferred script runs;
// app.js is the next deferred script and can arrive after that timer, or never.
// The guard that keeps a DELETE's fields in its body ships inside htmx.min.js,
// so the delete-account password must stay out of the URL either way.

const WRONG_ENTRY = 'WrongPass1';

async function submitDeleteAccountWithoutAppJs(page: Page): Promise<Request> {
  const deleteRequest = new Promise<Request>((resolve) => {
    void page.route(/\/api\/v1\/users\/current(\?|$)/, async (route) => {
      if (route.request().method() === 'DELETE') {
        resolve(route.request());
        // Answered here, so the probe never reaches the account.
        await route.fulfill({ status: 204 });
        return;
      }
      await route.continue();
    });
  });
  page.on('dialog', (dialog) => void dialog.accept());

  await page.goto('/settings', { waitUntil: 'commit' });
  const form = page.locator('form[hx-delete="/api/v1/users/current"]');
  await expect(form).toHaveAttribute('data-htmx-powered', 'true');
  // 00-core.js publishes this global first thing: app.js has not run.
  expect(await page.evaluate(() => 'ovumcyParseHTMLDocument' in window)).toBe(false);
  await page.evaluate(() => document.querySelectorAll('details').forEach((d) => (d.open = true)));

  await form.locator('input[name="password"]').fill(WRONG_ENTRY);
  await form.locator('button[type="submit"]').click();
  return deleteRequest;
}

function expectFieldsInBodyOnly(request: Request): void {
  const url = new URL(request.url());
  expect(url.search).toBe('');
  expect(request.url()).not.toContain(WRONG_ENTRY);
  const body = new URLSearchParams(request.postData() ?? '');
  expect(body.get('password')).toBe(WRONG_ENTRY);
  expect(body.get('csrf_token')).toBeTruthy();
}

test.describe('htmx guards do not wait for app.js', () => {
  test.beforeEach(async ({ page }) => {
    await registerOwnerViaUI(page, createCredentials('htmx-before-app'));
    await expectInlineRegisterRecoveryStep(page);
    await continueFromRecoveryCode(page);
    await completeOnboardingIfPresent(page);
  });

  test('a delayed app.js: the delete-account DELETE keeps the password in its body', async ({ page }) => {
    // Sign-up plus a page whose load waits on the held script runs 30-45 s on
    // a loaded host, past the default 30 s budget (WEB-601 D7).
    test.slow();
    let releaseAppJs = () => {};
    const appJsHeld = new Promise<void>((resolve) => (releaseAppJs = resolve));
    await page.route(/\/static\/js\/app\.js/, async (route) => {
      await appJsHeld;
      await route.continue().catch(() => {});
    });
    try {
      expectFieldsInBodyOnly(await submitDeleteAccountWithoutAppJs(page));
    } finally {
      releaseAppJs();
    }
  });

  test('a failed app.js: the delete-account DELETE keeps the password in its body', async ({ page }) => {
    await page.route(/\/static\/js\/app\.js/, (route) => route.abort());
    expectFieldsInBodyOnly(await submitDeleteAccountWithoutAppJs(page));
  });
});

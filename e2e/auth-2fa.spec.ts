import { expect, test, type Page } from './support/fixtures';
import { generateSync } from 'otplib';
import {
  completeOnboardingIfPresent,
  continueFromRecoveryCode,
  cookieByName,
  readRecoveryCode,
  createCredentials,
  loginViaUI,
  logoutViaAPI,
  registerOwnerViaUI,
} from './support/auth-helpers';
import { localeText } from './support/locale-helpers';

// The management view's own control, addressed by the endpoint its form posts
// to. `{ hasText: /disable/i }` used the localized caption as the sole
// discriminator between the enroll and disable submits, so the whole 2FA suite
// hinged on the English word "disable" surviving translation.
const DISABLE_2FA_SUBMIT =
  'form[hx-delete="/api/v1/users/current/2fa"] button[type="submit"]';

// Reads the raw TOTP secret from the visible manual-entry element on the
// enrollment page (the same string the user copies into their authenticator).
async function readTOTPSecret(page: Page): Promise<string> {
  const el = page.locator('[data-totp-manual-secret]');
  await expect(el).toBeVisible();
  // The page shows the seed in groups of four; authenticators ignore the spaces.
  const secret = ((await el.textContent()) ?? '').replace(/\s+/g, '');
  if (!secret) throw new Error('manual TOTP secret element is missing or empty');
  return secret;
}

// Returns the authenticator code of a step later than `claimedStep`. The server
// takes the current step and the one before it, never the next one, and a step
// already used is spent, so this waits for the clock to reach a newer step.
async function codeAfterStep(secret: string, claimedStep: number): Promise<string> {
  await expect
    .poll(currentTOTPStep, { timeout: 35_000, intervals: [1_000] })
    .toBeGreaterThan(claimedStep);
  return generateSync({ secret, strategy: 'totp' });
}

function currentTOTPStep(): number {
  return Math.floor(Date.now() / 30_000);
}

test.describe('Auth: TOTP two-factor authentication', () => {
  test('setup page shows QR code and manual secret before enrollment', async ({ page }) => {
    const creds = createCredentials('2fa-setup-qr');
    await registerOwnerViaUI(page, creds);
    await continueFromRecoveryCode(page);
    await completeOnboardingIfPresent(page);

    await page.goto('/settings/2fa');
    await expect(page).toHaveURL('/settings/2fa');

    // QR image rendered as inline data URI
    const qrImage = page.locator('img[src^="data:image/png;base64,"]');
    await expect(qrImage).toBeVisible();

    // Manual secret attribute present and non-empty
    const secret = await readTOTPSecret(page);
    expect(secret.length).toBeGreaterThan(10);

    // Shown beside the key and in the toast, spoken by one live region only.
    const copied = localeText('en', 'settings.2fa.secret_copied');
    await page.locator('[data-recovery-action="copy"]').click();
    await expect(page.locator('[data-recovery-status="copied"]')).toHaveText(copied);
    await expect(page.locator('[data-recovery-status="copied"]')).toBeVisible();
    await expect(
      page.locator('[aria-live], [role="status"], [role="alert"]').filter({ hasText: copied })
    ).toHaveCount(1);
  });

  test('enrolling with a valid code enables 2FA', async ({ page, context }) => {
    const creds = createCredentials('2fa-enroll');
    await registerOwnerViaUI(page, creds);
    await continueFromRecoveryCode(page);
    await completeOnboardingIfPresent(page);

    await page.goto('/settings/2fa');
    const secret = await readTOTPSecret(page);

    const code = generateSync({ secret, strategy: 'totp' });
    await page.locator('input[name="code"]').fill(code);
    await page.locator('#settings-2fa-enroll-password').fill(creds.password);
    await page.locator('form[action="/api/v1/users/current/2fa"] button[type="submit"]').click();
    // Form submit is HTMX-intercepted; the panel re-renders in place as the
    // enabled state with its success message in its live region. Reload to prove
    // the server holds TOTPEnabled=true.
    await expect(page.locator('#settings-2fa-panel [data-settings-2fa-enabled]')).toBeVisible({
      timeout: 5_000,
    });
    await expect(page.locator('#settings-2fa-status .status-ok')).toBeVisible({ timeout: 5_000 });
    await page.goto('/settings/2fa');

    // After successful enrollment the management view shows the disable button.
    await expect(page.locator(DISABLE_2FA_SUBMIT)).toBeVisible({ timeout: 5_000 });

    // The ovumcy_totp_setup cookie should be cleared.
    const setupCookie = await cookieByName(context, 'ovumcy_totp_setup');
    expect(setupCookie).toBeFalsy();
  });

  test('login after enrollment redirects to 2FA challenge page', async ({ page, context }) => {
    const creds = createCredentials('2fa-login-redirect');
    await registerOwnerViaUI(page, creds);
    await continueFromRecoveryCode(page);
    await completeOnboardingIfPresent(page);

    // Enroll
    await page.goto('/settings/2fa');
    const secret = await readTOTPSecret(page);
    const code = generateSync({ secret, strategy: 'totp' });
    await page.locator('input[name="code"]').fill(code);
    await page.locator('#settings-2fa-enroll-password').fill(creds.password);
    await page.locator('form[action="/api/v1/users/current/2fa"] button[type="submit"]').click();
    // Form submit is HTMX-intercepted; the panel re-renders in place as the
    // enabled state with its success message in its live region. Reload to prove
    // the server holds TOTPEnabled=true.
    await expect(page.locator('#settings-2fa-panel [data-settings-2fa-enabled]')).toBeVisible({
      timeout: 5_000,
    });
    await expect(page.locator('#settings-2fa-status .status-ok')).toBeVisible({ timeout: 5_000 });
    await page.goto('/settings/2fa');
    await expect(page.locator(DISABLE_2FA_SUBMIT)).toBeVisible({ timeout: 5_000 });

    // Log out (must be DELETE+CSRF; GET to /api/v1/sessions/current is rejected).
    await logoutViaAPI(page);

    // Log back in — should hit challenge page. The wait binds to this click's own
    // POST /api/v1/sessions and reads its answer: the 303 to /auth/2fa is what
    // "the challenge was demanded" actually means, and it is settled on the server
    // before any navigation starts. Polling only the landed URL made the assertion
    // race the redirect, which is what kept this test permanently skipped on webkit.
    await page.goto('/login');
    await page.locator('input[name="email"]').fill(creds.email);
    await page.locator('input[name="password"]').fill(creds.password);
    const [loginRequest] = await Promise.all([
      page.waitForRequest(
        (candidate) =>
          candidate.method() === 'POST' && new URL(candidate.url()).pathname === '/api/v1/sessions'
      ),
      page.locator('form[action="/api/v1/sessions"] button[type="submit"]').click(),
    ]);
    const loginResponse = await loginRequest.response();
    expect(loginResponse, 'expected a response for POST /api/v1/sessions').not.toBeNull();
    expect(
      loginResponse!.status(),
      `POST /api/v1/sessions answered ${loginResponse!.status()}, want a 303 redirect`
    ).toBe(303);
    expect(loginResponse!.headers()['location']).toBe('/auth/2fa');

    await expect(page).toHaveURL('/auth/2fa', { timeout: 5_000 });

    // A pending TOTP cookie must be present (no auth session yet)
    const authCookie = await cookieByName(context, 'ovumcy_auth');
    expect(authCookie).toBeFalsy();
    const pendingCookie = await cookieByName(context, 'ovumcy_totp_pending');
    expect(pendingCookie).toBeTruthy();
  });

  test('completing the challenge with a valid code issues a session', async ({
    page,
    context,
  }) => {
    // Waits for the next code step.
    test.slow();
    const creds = createCredentials('2fa-challenge-valid');
    await registerOwnerViaUI(page, creds);
    await continueFromRecoveryCode(page);
    await completeOnboardingIfPresent(page);

    // Enroll
    await page.goto('/settings/2fa');
    const secret = await readTOTPSecret(page);
    const enrolledStep = currentTOTPStep();
    const enrollCode = generateSync({ secret, strategy: 'totp', epoch: enrolledStep * 30 });
    await page.locator('input[name="code"]').fill(enrollCode);
    await page.locator('#settings-2fa-enroll-password').fill(creds.password);
    await page.locator('form[action="/api/v1/users/current/2fa"] button[type="submit"]').click();
    // Form submit is HTMX-intercepted; the panel re-renders in place as the
    // enabled state with its success message in its live region. Reload to prove
    // the server holds TOTPEnabled=true.
    await expect(page.locator('#settings-2fa-panel [data-settings-2fa-enabled]')).toBeVisible({
      timeout: 5_000,
    });
    await expect(page.locator('#settings-2fa-status .status-ok')).toBeVisible({ timeout: 5_000 });
    await page.goto('/settings/2fa');
    await expect(page.locator(DISABLE_2FA_SUBMIT)).toBeVisible({ timeout: 5_000 });

    // Log out (must be DELETE+CSRF; GET to /api/v1/sessions/current is rejected).
    await logoutViaAPI(page);

    // Log back in
    await page.goto('/login');
    await page.locator('input[name="email"]').fill(creds.email);
    await page.locator('input[name="password"]').fill(creds.password);
    await page.locator('form[action="/api/v1/sessions"] button[type="submit"]').click();
    await expect(page).toHaveURL('/auth/2fa', { timeout: 5_000 });

    // Provide valid code on the challenge page. Enrollment consumed the step its
    // code matched, so the challenge needs a newer one.
    await page.locator('input[name="code"]').fill(await codeAfterStep(secret, enrolledStep));
    await page.locator('form[action="/api/v1/sessions/2fa-challenge"] button[type="submit"]').click();

    // Should be on the dashboard
    await expect(page).toHaveURL('/', { timeout: 5_000 });
    const authCookie = await cookieByName(context, 'ovumcy_auth');
    expect(authCookie).toBeTruthy();
  });

  test('invalid code on challenge page is rejected without issuing a session', async ({
    page,
    context,
  }) => {
    const creds = createCredentials('2fa-challenge-invalid');
    await registerOwnerViaUI(page, creds);
    await continueFromRecoveryCode(page);
    await completeOnboardingIfPresent(page);

    // Enroll
    await page.goto('/settings/2fa');
    const secret = await readTOTPSecret(page);
    const enrollCode = generateSync({ secret, strategy: 'totp' });
    await page.locator('input[name="code"]').fill(enrollCode);
    await page.locator('#settings-2fa-enroll-password').fill(creds.password);
    await page.locator('form[action="/api/v1/users/current/2fa"] button[type="submit"]').click();
    // Form submit is HTMX-intercepted; the panel re-renders in place as the
    // enabled state with its success message in its live region. Reload to prove
    // the server holds TOTPEnabled=true.
    await expect(page.locator('#settings-2fa-panel [data-settings-2fa-enabled]')).toBeVisible({
      timeout: 5_000,
    });
    await expect(page.locator('#settings-2fa-status .status-ok')).toBeVisible({ timeout: 5_000 });
    await page.goto('/settings/2fa');
    await expect(page.locator(DISABLE_2FA_SUBMIT)).toBeVisible({ timeout: 5_000 });

    // Log out (must be DELETE+CSRF; GET to /api/v1/sessions/current is rejected).
    await logoutViaAPI(page);

    // Log back in
    await page.goto('/login');
    await page.locator('input[name="email"]').fill(creds.email);
    await page.locator('input[name="password"]').fill(creds.password);
    await page.locator('form[action="/api/v1/sessions"] button[type="submit"]').click();
    await expect(page).toHaveURL('/auth/2fa', { timeout: 5_000 });

    // Submit wrong code
    await page.locator('input[name="code"]').fill('000000');
    await page.locator('form[action="/api/v1/sessions/2fa-challenge"] button[type="submit"]').click();

    // Should stay on challenge page
    await expect(page).toHaveURL('/auth/2fa', { timeout: 5_000 });
    // Positive anchor: the challenge endpoint ran and rejected this exact code.
    // Without it, a handler that unconditionally bounces back to /auth/2fa
    // passes both negative assertions around it.
    await expect(
      page.locator('[data-auth-server-error][data-error-key="error.totp_invalid_code"]')
    ).toBeVisible();
    const authCookie = await cookieByName(context, 'ovumcy_auth');
    expect(authCookie).toBeFalsy();
  });

  test('disabling 2FA with correct password stops the challenge on next login', async ({
    page,
    context,
  }) => {
    // Waits for the next code step.
    test.slow();
    const creds = createCredentials('2fa-disable');
    await registerOwnerViaUI(page, creds);
    await continueFromRecoveryCode(page);
    await completeOnboardingIfPresent(page);

    // Enroll
    await page.goto('/settings/2fa');
    const secret = await readTOTPSecret(page);
    const enrolledStep = currentTOTPStep();
    const enrollCode = generateSync({ secret, strategy: 'totp', epoch: enrolledStep * 30 });
    await page.locator('input[name="code"]').fill(enrollCode);
    await page.locator('#settings-2fa-enroll-password').fill(creds.password);
    await page.locator('form[action="/api/v1/users/current/2fa"] button[type="submit"]').click();
    // Form submit is HTMX-intercepted; the panel re-renders in place as the
    // enabled state with its success message in its live region. Reload to prove
    // the server holds TOTPEnabled=true.
    await expect(page.locator('#settings-2fa-panel [data-settings-2fa-enabled]')).toBeVisible({
      timeout: 5_000,
    });
    await expect(page.locator('#settings-2fa-status .status-ok')).toBeVisible({ timeout: 5_000 });
    await page.goto('/settings/2fa');
    await expect(page.locator(DISABLE_2FA_SUBMIT)).toBeVisible({ timeout: 5_000 });

    // Disable: the password plus a current authenticator code. The enrollment
    // claimed its own step, so this waits for a newer one.
    const disableCode = await codeAfterStep(secret, enrolledStep);
    await page.locator('input[name="password"]').fill(creds.password);
    await page.locator('[data-settings-2fa-disable-code]').fill(disableCode);
    await page.locator(DISABLE_2FA_SUBMIT).click();
    // The password and the code are the confirmation: the form submits with no modal.
    await expect(page.locator('#confirm-modal')).toBeHidden();
    // HTMX-intercepted; the panel re-renders in place as the disabled state with
    // its success status. Reload to render the setup view (DB now has
    // TOTPEnabled=false).
    await expect(page.locator('#settings-2fa-panel [data-settings-2fa-disabled]')).toBeVisible({
      timeout: 5_000,
    });
    await expect(page.locator('#settings-2fa-status .status-ok')).toBeVisible({ timeout: 5_000 });
    await page.goto('/settings/2fa');

    // After disabling, the QR setup view should reappear.
    await expect(page.locator('img[src^="data:image/png;base64,"]')).toBeVisible({
      timeout: 5_000,
    });

    // Log out and back in — should land directly on dashboard (no challenge)
    await logoutViaAPI(page);
    await loginViaUI(page, creds);
    await expect(page).not.toHaveURL('/auth/2fa');

    const authCookie = await cookieByName(context, 'ovumcy_auth');
    expect(authCookie).toBeTruthy();
  });

  test('disabling 2FA needs a code; the recovery code works once and is spent', async ({ page }) => {
    const creds = createCredentials('2fa-disable-recovery');
    await registerOwnerViaUI(page, creds);
    const recoveryCode = await readRecoveryCode(page);
    await continueFromRecoveryCode(page);
    await completeOnboardingIfPresent(page);

    await page.goto('/settings/2fa');
    const secret = await readTOTPSecret(page);
    await page.locator('input[name="code"]').fill(generateSync({ secret, strategy: 'totp' }));
    await page.locator('#settings-2fa-enroll-password').fill(creds.password);
    await page.locator('form[action="/api/v1/users/current/2fa"] button[type="submit"]').click();
    await expect(page.locator('#settings-2fa-panel [data-settings-2fa-enabled]')).toBeVisible({
      timeout: 5_000,
    });

    // A wrong code with the right password is refused and 2FA stays on.
    await page.locator('input[name="password"]').fill(creds.password);
    await page.locator('[data-settings-2fa-disable-code]').fill('OVUM-AAAA-BBBB-CCCC');
    await page.locator(DISABLE_2FA_SUBMIT).click();
    // The client adopts only the refusal's text into a bare .status-error.
    await expect(page.locator('#settings-2fa-status .status-error')).toBeVisible({ timeout: 5_000 });
    await expect(page.locator('#settings-2fa-panel [data-settings-2fa-enabled]')).toBeVisible();

    // The recovery code turns it off and the panel points at a new one.
    await page.locator('input[name="password"]').fill(creds.password);
    await page.locator('[data-settings-2fa-disable-code]').fill(recoveryCode);
    await page.locator(DISABLE_2FA_SUBMIT).click();
    await expect(page.locator('#settings-2fa-panel [data-settings-2fa-disabled]')).toBeVisible({
      timeout: 5_000,
    });
    await expect(
      page.locator('#settings-2fa-panel [data-settings-2fa-recovery-code-spent]')
    ).toBeVisible();

    // Re-enable; the spent recovery code no longer confirms a disable.
    await page.goto('/settings/2fa');
    const secondSecret = await readTOTPSecret(page);
    await page.locator('input[name="code"]').fill(generateSync({ secret: secondSecret, strategy: 'totp' }));
    await page.locator('#settings-2fa-enroll-password').fill(creds.password);
    await page.locator('form[action="/api/v1/users/current/2fa"] button[type="submit"]').click();
    await expect(page.locator('#settings-2fa-panel [data-settings-2fa-enabled]')).toBeVisible({
      timeout: 5_000,
    });
    await page.locator('input[name="password"]').fill(creds.password);
    await page.locator('[data-settings-2fa-disable-code]').fill(recoveryCode);
    await page.locator(DISABLE_2FA_SUBMIT).click();
    // The client adopts only the refusal's text into a bare .status-error.
    await expect(page.locator('#settings-2fa-status .status-error')).toBeVisible({ timeout: 5_000 });
    await expect(page.locator('#settings-2fa-panel [data-settings-2fa-enabled]')).toBeVisible();
  });
});

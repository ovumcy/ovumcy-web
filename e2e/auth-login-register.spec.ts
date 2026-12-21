import { expect, test } from './support/fixtures';
import { openSettingsSection } from './support/settings-section-helpers';
import {
  apiOriginHeader,
  completeOnboardingIfPresent,
  continueFromRecoveryCode,
  cookieByName,
  createCredentials,
  expectInlineRegisterRecoveryStep,
  expectNoSensitiveAuthParams,
  expectValueNotInWebStorage,
  loginViaUI,
  logoutViaAPI,
  pathOf,
  readRecoveryCode,
  registerOwnerViaUI,
  requestSubmitForm,
  clickSignOut,
} from './support/auth-helpers';

test.describe('Auth: register, login, logout', () => {
  test('registers valid account and lands on inline recovery step without PII in URL', async ({
    page,
    context,
  }) => {
    const creds = createCredentials('auth-register');

    await registerOwnerViaUI(page, creds);

    await expectInlineRegisterRecoveryStep(page);
    expectNoSensitiveAuthParams(page.url());
    await readRecoveryCode(page);

    const authCookie = await cookieByName(context, 'ovumcy_auth');
    const recoveryCookie = await cookieByName(context, 'ovumcy_recovery_code');

    expect(authCookie).toBeTruthy();
    expect(recoveryCookie).toBeFalsy();
  });

  test('register duplicate email is silenced and does not leak account existence', async ({
    page,
    context,
  }) => {
    // Cookie-less register flow: POST /api/v1/users returns the same
    // status, body, and single sealed ovumcy_register_pickup cookie for
    // both new and duplicate emails. GET /register/welcome then exchanges
    // a valid pickup for auth + recovery cookies (lands on /register with
    // the inline recovery surface) or, for a decoy pickup that resolves
    // to no user, redirects to /login with a neutral flash. The duplicate
    // branch therefore lands on /login, not /register; what matters for
    // the no-leak property is that no auth / recovery cookies are issued
    // and that any displayed flash text does not confirm or deny that the
    // email already exists. See SECURITY.md "Register enumeration".
    const creds = createCredentials('auth-duplicate');

    await registerOwnerViaUI(page, creds);
    await expectInlineRegisterRecoveryStep(page);

    await logoutViaAPI(page);
    await registerOwnerViaUI(page, creds);

    await expect(page).toHaveURL(/\/login(?:\?.*)?$/);
    expectNoSensitiveAuthParams(page.url());

    for (const name of ['ovumcy_auth', 'ovumcy_recovery_code']) {
      expect(await cookieByName(context, name)).toBeUndefined();
    }

    const errorBanner = page.locator('.status-error');
    const bannerCount = await errorBanner.count();
    if (bannerCount > 0) {
      const message = (await errorBanner.first().textContent())?.toLowerCase() ?? '';
      for (const forbidden of ['already', 'exists', 'taken', 'in use', 'registered']) {
        expect(message).not.toContain(forbidden);
      }
    }
  });

  test('register mismatch password shows form error without leaking query params', async ({ page }) => {
    const creds = createCredentials('auth-mismatch');

    await registerOwnerViaUI(page, creds, 'DifferentPass2');

    await expect(page).toHaveURL(/\/register$/);
    expectNoSensitiveAuthParams(page.url());
    await expect(page.locator('#register-client-status .status-error')).toBeVisible();
    await expect(page.locator('#register-password')).toHaveValue(creds.password);
    await expect(page.locator('#register-confirm-password')).toHaveValue('DifferentPass2');
  });

  test('register weak password shows validation error without leaking query params', async ({ page }) => {
    // Seven characters: the length minimum is the only client-side rule.
    const creds = createCredentials('auth-weak', 'weak123');
    let registerRequests = 0;

    page.on('request', (request) => {
      if (request.method() === 'POST' && request.url().includes('/api/v1/users')) {
        registerRequests += 1;
      }
    });

    await page.goto('/register');
    await expect(page).toHaveURL(/\/register(?:\?.*)?$/);

    const checklist = page.locator('[data-password-guidance]');
    await expect(checklist.locator('[data-password-rule-item="length"]')).toHaveAttribute(
      'data-met',
      'false'
    );

    await page.locator('#register-email').fill(creds.email);
    await page.locator('#register-password').fill(creds.password);
    await page.locator('#register-confirm-password').fill(creds.password);

    // The policy has no composition rule, so the checklist is the length item
    // alone: seven characters leave it unmet and nothing else is rendered.
    await expect(checklist.locator('[data-password-rule-item="length"]')).toHaveAttribute(
      'data-met',
      'false'
    );
    await expect(checklist.locator('[data-password-rule-item]')).toHaveCount(1);

    await requestSubmitForm(page.locator('form[action="/api/v1/users"]'));

    await expect(page).toHaveURL(/\/register$/);
    expectNoSensitiveAuthParams(page.url());
    await expect(page.locator('#register-client-status .status-error')).toBeVisible();
    await expect(page.locator('#register-email')).toHaveValue(creds.email);
    await expect(page.locator('#register-password')).toHaveValue(creds.password);
    await expect(page.locator('#register-confirm-password')).toHaveValue(creds.password);
    expect(registerRequests).toBe(0);
  });

  test('register password over the 72-byte limit is rejected server-side with a localized error', async ({
    page,
  }) => {
    // 73 bytes of ASCII: satisfies the client-side checklist (the minimum
    // length), so the submit reaches the server, which enforces
    // the bcrypt 72-byte input cap as a stable validation error. The form
    // intentionally has no maxlength attribute — server validation owns the
    // upper bound.
    //
    // The key asserted here is the LENGTH one, kept apart from the
    // weak-password key whose copy recites the minimum the password meets.
    const longPassword = `Aa1${'x'.repeat(70)}`;
    const creds = createCredentials('auth-long-pass', longPassword);

    await registerOwnerViaUI(page, creds);

    await expect(page).toHaveURL(/\/register$/);
    expectNoSensitiveAuthParams(page.url());
    await expect(
      page.locator('[data-auth-server-error][data-error-key="auth.error.password_too_long"]')
    ).toBeVisible();
    await expect(
      page.locator('[data-auth-server-error][data-error-key="auth.error.weak_password"]')
    ).toHaveCount(0);
  });

  test('register password on the common-password list shows the too-common error', async ({
    page,
  }) => {
    // The client checks only the length, so a listed password reaches the
    // server through the form and is refused there with its own key.
    const creds = createCredentials('auth-common', '123456789');

    await registerOwnerViaUI(page, creds);

    await expect(page).toHaveURL(/\/register$/);
    expectNoSensitiveAuthParams(page.url());
    await expect(
      page.locator('[data-auth-server-error][data-error-key="auth.error.password_too_common"]')
    ).toBeVisible();
    await expect(
      page.locator('[data-auth-server-error][data-error-key="auth.error.weak_password"]')
    ).toHaveCount(0);
  });

  test('register password under the minimum length keeps the weak-password error', async ({
    page,
  }) => {
    // The sibling of the cases above, so each rule is pinned on its own rather
    // than one message standing in for several.
    //
    // This one cannot be driven through the form: the client-side checklist
    // enforces the minimum length, so a too-short password never reaches
    // the server from the UI. Driving POST /api/v1/users directly is the
    // sanctioned way round that — with an explicit Origin, since the harness
    // serves over TLS whenever COOKIE_SECURE is on and the CSRF middleware
    // validates it. The redirect is pinned rather than followed, then the
    // flash-backed render is read on the next load.
    await page.goto('/register');
    await expect(page.locator('#register-form')).toBeVisible();

    const csrfToken =
      (await page.locator('meta[name="csrf-token"]').getAttribute('content')) ?? '';
    expect(csrfToken).not.toBe('');

    // Seven characters, one under the minimum.
    const weakPassword = 'abc1234';
    expect(weakPassword.length).toBeLessThan(8);

    const response = await page.request.post('/api/v1/users', {
      headers: apiOriginHeader(page),
      form: {
        csrf_token: csrfToken,
        email: createCredentials('auth-weak-classes').email,
        password: weakPassword,
        confirm_password: weakPassword,
        consent: 'true',
      },
      maxRedirects: 0,
    });
    expect(response.status()).toBe(303);
    expectNoSensitiveAuthParams(
      new URL(String(response.headers()['location'] ?? '/register'), page.url()).toString()
    );

    await page.goto('/register');
    await expect(
      page.locator('[data-auth-server-error][data-error-key="auth.error.weak_password"]')
    ).toBeVisible();
    await expect(
      page.locator('[data-auth-server-error][data-error-key="auth.error.password_too_long"]')
    ).toHaveCount(0);
  });

  test('register form rejects invalid email via browser validation', async ({ page }) => {
    await page.goto('/register');
    await expect(page).toHaveURL(/\/register(?:\?.*)?$/);
    await expect(page.locator('#register-form')).toHaveAttribute('novalidate', '');

    await page.locator('#register-email').fill('not-an-email');
    await page.locator('#register-password').fill('StrongPass1');
    await page.locator('#register-confirm-password').fill('StrongPass1');

    const emailInput = page.locator('#register-email');
    const isValidBeforeSubmit = await emailInput.evaluate(
      (element) => (element as HTMLInputElement).checkValidity()
    );
    expect(isValidBeforeSubmit).toBe(false);

    await page.locator('form[action="/api/v1/users"] button[type="submit"]').click();
    await expect(page).toHaveURL(/\/register(?:\?.*)?$/);
    await expect(page.locator('#register-client-status .status-error')).toBeVisible();
  });

  test('register form rejects emoji email via client validation', async ({ page }) => {
    // The `page.on('console')` collector that used to live here — the suite's
    // only error handler — is now the shared fixture's job, and it is
    // stricter: it fails this test on ANY unallowlisted console error, not
    // just on the invalid-pattern one below. One mechanism, every spec.
    await page.goto('/register');
    await expect(page).toHaveURL(/\/register(?:\?.*)?$/);

    await page.locator('#register-email').fill('test😀@test.com');
    await page.locator('#register-password').fill('StrongPass1');
    await page.locator('#register-confirm-password').fill('StrongPass1');

    const emailInput = page.locator('#register-email');
    const isValidBeforeSubmit = await emailInput.evaluate(
      (element) => (element as HTMLInputElement).checkValidity()
    );
    expect(isValidBeforeSubmit).toBe(false);

    // The client validator copies the message the form declared in
    // data-email-message; compare against that declaration rather than a
    // three-of-six-languages regex whose alternation matched whichever branch
    // happened to be rendered. Asserting the declaration is non-empty first
    // stops an empty attribute from passing against an empty status.
    const declaredEmailMessage = (
      (await page.locator('#register-form').getAttribute('data-email-message')) ?? ''
    ).trim();
    expect(declaredEmailMessage, 'the register form must declare data-email-message').not.toBe('');

    await page.locator('form[action="/api/v1/users"] button[type="submit"]').click();
    await expect(page).toHaveURL(/\/register(?:\?.*)?$/);
    await expect(page.locator('#register-client-status .status-error')).toContainText(
      declaredEmailMessage
    );
    // The "Pattern attribute value ... is not a valid regular expression"
    // console error this test used to look for is covered by the fixture,
    // which is why the local collector is gone.
  });

  test('register empty submit validates in top-down order and places the error next to the active field', async ({
    page,
  }) => {
    await page.goto('/register');
    await expect(page).toHaveURL(/\/register(?:\?.*)?$/);

    const form = page.locator('form[action="/api/v1/users"]');
    const status = page.locator('#register-client-status');
    const email = page.locator('#register-email');
    const password = page.locator('#register-password');
    const confirm = page.locator('#register-confirm-password');
    const passwordField = page.locator('.password-field', { has: password });
    const confirmField = page.locator('.password-field', { has: confirm });

    await requestSubmitForm(form);
    await expect(status.locator('.status-error')).toBeVisible();
    await expect(email).toBeFocused();
    await expect(page.locator('#register-email + #register-client-status')).toHaveCount(1);

    const emailValue = `ordered-${Date.now()}@example.com`;
    await email.fill(emailValue);
    await requestSubmitForm(form);
    await expect(password).toBeFocused();
    expect(await passwordField.evaluate((node) => node.nextElementSibling?.id || '')).toBe(
      'register-client-status'
    );

    await password.fill('StrongPass1');
    await requestSubmitForm(form);
    await expect(confirm).toBeFocused();
    expect(await confirmField.evaluate((node) => node.nextElementSibling?.id || '')).toBe(
      'register-client-status'
    );
  });

  test('login form uses custom validation and clears invalid-credentials banner on input', async ({
    page,
  }) => {
    const creds = createCredentials('auth-login-banner-clear');

    await registerOwnerViaUI(page, creds);
    await expectInlineRegisterRecoveryStep(page);
    await logoutViaAPI(page);

    await page.goto('/login');
    await expect(page.locator('#login-form')).toHaveAttribute('novalidate', '');

    await page.locator('form[action="/api/v1/sessions"] button[type="submit"]').click();
    await expect(page.locator('#login-client-status .status-error')).toBeVisible();

    await page.locator('#login-email').fill(creds.email);
    await page.locator('#login-password').fill('WrongPass1');
    await page.locator('form[action="/api/v1/sessions"] button[type="submit"]').click();

    const serverError = page.locator('[data-auth-server-error]');
    await expect(serverError).toBeVisible();

    await page.locator('#login-password').fill('StillWrong2');
    await expect(serverError).toHaveCount(0);
  });

  test('login wrong password does not restore email or password from browser storage', async ({
    page,
  }) => {
    const creds = createCredentials('auth-login-no-password-draft');
    const attemptedPassword = 'WrongPass1';

    await registerOwnerViaUI(page, creds);
    await expectInlineRegisterRecoveryStep(page);
    await logoutViaAPI(page);

    await page.goto('/login');
    await page.locator('#login-email').fill(creds.email);
    await page.locator('#login-password').fill(attemptedPassword);
    await page.locator('form[action="/api/v1/sessions"] button[type="submit"]').click();

    await expect(page).toHaveURL(/\/login$/);
    expectNoSensitiveAuthParams(page.url());
    await expect(page.locator('[data-auth-server-error]')).toBeVisible();
    // H-2: email PII no longer round-trips through the flash cookie, so the
    // field is not repopulated after a failed login.
    await expect(page.locator('#login-email')).toHaveValue('');
    await expect(page.locator('#login-password')).toHaveValue('');
    await expect(page.locator('#login-password')).toBeFocused();
    await expectValueNotInWebStorage(page, attemptedPassword);
  });

  test('login wrong password and unknown email return same generic error message', async ({ page }) => {
    const creds = createCredentials('auth-generic-login');

    await registerOwnerViaUI(page, creds);
    await expectInlineRegisterRecoveryStep(page);

    await logoutViaAPI(page);

    await page.goto('/login');
    await page.locator('#login-email').fill(creds.email);
    await page.locator('#login-password').fill('WrongPass1');
    await page.locator('form[action="/api/v1/sessions"] button[type="submit"]').click();

    await expect(page).toHaveURL(/\/login$/);
    expectNoSensitiveAuthParams(page.url());
    const wrongPasswordMessage = ((await page.locator('.status-error').textContent()) ?? '').trim();

    await page.goto('/login');
    await page.locator('#login-email').fill(createCredentials('auth-missing-email').email);
    await page.locator('#login-password').fill('WrongPass1');
    await page.locator('form[action="/api/v1/sessions"] button[type="submit"]').click();

    await expect(page).toHaveURL(/\/login$/);
    expectNoSensitiveAuthParams(page.url());
    const missingEmailMessage = ((await page.locator('.status-error').textContent()) ?? '').trim();

    expect(wrongPasswordMessage).toBeTruthy();
    expect(missingEmailMessage).toBe(wrongPasswordMessage);
  });

  test('remember me controls auth cookie persistence (session vs 30 days)', async ({ page, context }) => {
    const creds = createCredentials('auth-remember');

    await registerOwnerViaUI(page, creds);
    await expectInlineRegisterRecoveryStep(page);
    await continueFromRecoveryCode(page);
    await completeOnboardingIfPresent(page);

    await logoutViaAPI(page);
    await loginViaUI(page, creds, false);
    await expect(page).toHaveURL(/\/dashboard$/);

    const sessionCookie = await cookieByName(context, 'ovumcy_auth');
    expect(sessionCookie).toBeTruthy();
    expect(sessionCookie?.expires ?? 0).toBeLessThanOrEqual(0);

    await logoutViaAPI(page);
    await loginViaUI(page, creds, true);
    await expect(page).toHaveURL(/\/dashboard$/);

    const persistentCookie = await cookieByName(context, 'ovumcy_auth');
    expect(persistentCookie).toBeTruthy();
    expect(persistentCookie?.expires ?? 0).toBeGreaterThan(
      Math.floor(Date.now() / 1000) + 20 * 24 * 60 * 60
    );
  });

  test('password visibility toggles work on login, register and settings forms', async ({ page }) => {
    const assertToggle = async (inputSelector: string, toggleSelector: string) => {
      await expect(page.locator(`${toggleSelector} svg.password-toggle-svg`)).toBeVisible();
      await expect(page.locator(inputSelector)).toHaveAttribute('type', 'password');
      await page.locator(toggleSelector).click();
      await expect(page.locator(inputSelector)).toHaveAttribute('type', 'text');
      await expect(page.locator(`${toggleSelector} svg.password-toggle-svg`)).toBeVisible();
      await page.locator(toggleSelector).click();
      await expect(page.locator(inputSelector)).toHaveAttribute('type', 'password');
    };

    await page.goto('/login');
    await assertToggle('#login-password', '#login-password + [data-password-toggle]');

    await page.goto('/register');
    await assertToggle('#register-password', '#register-password + [data-password-toggle]');
    await assertToggle(
      '#register-confirm-password',
      '#register-confirm-password + [data-password-toggle]'
    );

    const creds = createCredentials('auth-toggle-settings');
    await registerOwnerViaUI(page, creds);
    await expectInlineRegisterRecoveryStep(page);
    await continueFromRecoveryCode(page);
    await completeOnboardingIfPresent(page);

    await openSettingsSection(page, 'settings-account');
    await expect(page).toHaveURL(/\/settings(#[\w-]+)?$/);
    await assertToggle(
      '#settings-current-password',
      '#settings-current-password + [data-password-toggle]'
    );
  });

  test('logout via UI redirects to login and blocks protected pages after back navigation', async ({
    page,
  }) => {
    const creds = createCredentials('auth-logout-ui');
    let logoutRequests = 0;

    page.on('request', (request) => {
      if (request.method() === 'POST' && request.url().includes('/logout')) {
        logoutRequests += 1;
      }
    });

    await registerOwnerViaUI(page, creds);
    await expectInlineRegisterRecoveryStep(page);
    await continueFromRecoveryCode(page);
    await completeOnboardingIfPresent(page);

    await clickSignOut(page);
    await expect(page.locator('#confirm-modal')).toBeVisible();
    await page.locator('#confirm-modal-accept').click();

    await expect.poll(() => logoutRequests).toBe(1);
    await expect(page).toHaveURL(/\/login$/);

    await page.goto('/dashboard');
    await expect(page).toHaveURL(/\/login$/);

    await page.goBack();
    expect(pathOf(page.url())).toBe('/login');
  });

  test('authenticated user is redirected away from /login and /register', async ({ page }) => {
    const creds = createCredentials('auth-redirects');

    await registerOwnerViaUI(page, creds);
    await expectInlineRegisterRecoveryStep(page);

    await page.goto('/login');
    await expect(page).toHaveURL(/\/onboarding(?:\?.*)?$/);

    await page.goto('/register');
    await expect(page).toHaveURL(/\/onboarding(?:\?.*)?$/);

    await completeOnboardingIfPresent(page);

    await page.goto('/login');
    await expect(page).toHaveURL(/\/dashboard$/);

    await page.goto('/register');
    await expect(page).toHaveURL(/\/dashboard$/);
  });
});

test.describe('Auth: registration mode closed', () => {
  test.skip(process.env.REGISTRATION_MODE !== 'closed', 'Requires REGISTRATION_MODE=closed');

  test('closed mode hides signup CTA and shows disabled register state', async ({ page }) => {
    await page.goto('/login');
    await expect(page).toHaveURL(/\/login(?:\?.*)?$/);
    await expect(page.locator('[data-auth-signup-cta]')).toHaveCount(0);

    await page.goto('/register');
    await expect(page).toHaveURL(/\/register(?:\?.*)?$/);
    expectNoSensitiveAuthParams(page.url());
    await expect(page.locator('[data-registration-disabled]')).toBeVisible();
    await expect(page.locator('#register-form')).toHaveCount(0);
    await expect(page.locator('[data-auth-switch]')).toHaveAttribute('href', '/login');
  });
});

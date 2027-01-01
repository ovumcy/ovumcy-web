import { expect, test, type Page } from './support/fixtures';
import {
  DEFAULT_STRONG_PASSWORD,
  completeOnboardingIfPresent,
  continueFromRecoveryCode,
  cookieByName,
  expectInlineRegisterRecoveryStep,
  expectNoSensitiveAuthParams,
  loginViaUI,
  registerOwnerViaUI,
  registrationSettleTimeout,
  clickSignOut,
} from './support/auth-helpers';
import { openSettingsSection, revealSettingsSection } from './support/settings-section-helpers';
import { localeText } from './support/locale-helpers';

const oidcEnabled = process.env.OIDC_ENABLED === 'true';
const localOIDCProvider = process.env.E2E_OIDC_PROVIDER === 'local';
const loginMode = process.env.OIDC_LOGIN_MODE ?? 'hybrid';
const logoutMode = process.env.OIDC_LOGOUT_MODE ?? 'local';
const autoProvisionEnabled = process.env.OIDC_AUTO_PROVISION === 'true';
const providerEmail = process.env.OIDC_TEST_PROVIDER_EMAIL ?? 'oidc-browser@example.com';
const providerIssuer = process.env.OIDC_ISSUER_URL ?? '';
const providerEmailFromUserInfo =
  (process.env.OIDC_TEST_PROVIDER_EMAIL_CLAIMS ?? '').trim().toLowerCase() === 'userinfo';

// The environments this file runs in, each with the setup its tests need. Every
// test below belongs to one; without that setup it skips, which a job reports
// as green.
const provisioningProvider = localOIDCProvider && loginMode === 'oidc_only' && autoProvisionEnabled;
const lanes = {
  unavailable: oidcEnabled && !localOIDCProvider,
  hybrid: localOIDCProvider && loginMode === 'hybrid',
  oidc_only: provisioningProvider && ['provider', 'auto'].includes(logoutMode),
  userinfo: provisioningProvider && providerEmailFromUserInfo,
};
type Lane = keyof typeof lanes;

// CI names the lane it asks for, once per run of this file: that lane's tests
// then fail instead of skipping when the setup is missing, and a run in which
// none of them ran is red.
const requiredLane = process.env.E2E_OIDC_LANE_REQUIRED ?? '';
if (requiredLane !== '' && !(requiredLane in lanes)) {
  throw new Error(`E2E_OIDC_LANE_REQUIRED names no lane of this file: ${requiredLane}`);
}
let requiredLaneRuns = 0;

function runOnlyIn(lane: Lane, ready: boolean, needs: string): void {
  if (requiredLane === lane) {
    expect(ready, needs).toBe(true);
    requiredLaneRuns += 1;
    return;
  }
  test.skip(!ready, needs);
}

// `requireLocalPasswordSetup` is what separates the two callers, and it is a
// parameter rather than a plain `if` because the difference is not incidental:
// the first caller is the test OF the setup flow and must redden when the form
// is missing, while the second signs in on an account the first already enrolled
// — the form is legitimately gone by then, and its own subject is the logout
// bridge. Left as a bare `if`, the setup test passed vacuously whenever the form
// failed to render at all.
//
// What it asserts is the password SECTION, not the setup variant of it. The
// lane resets nothing between tests and CI runs with retries, so an attempt
// that enrols the password and then fails later leaves every retry facing an
// account that is already enrolled: demanding the setup form there would fail
// on state this test itself created, turning one flake into a permanent red
// that hides the original cause. Both variants of the section carry the same
// id, so a page that rendered neither — the vacuous pass this parameter exists
// to close — still reddens.
async function signInViaOIDCOnlyAndEnableLocalPassword(
  page: Page,
  { requireLocalPasswordSetup }: { requireLocalPasswordSetup: boolean },
) {
  await page.goto('/login');
  await expect(page).toHaveURL(/\/login(?:\?.*)?$/);
  await expect(page.locator('#login-form')).toHaveCount(0);
  await expect(page.locator('[data-auth-signup-cta]')).toHaveCount(0);
  await expect(page.locator('a[href="/forgot-password"]')).toHaveCount(0);
  await expect(page.locator('[data-auth-sso-cta]')).toBeVisible();

  await page.locator('[data-auth-sso-cta]').click();
  await completeOnboardingIfPresent(page);
  await expect(page).toHaveURL(/\/dashboard(?:\?.*)?$/);

  await openSettingsSection(page, 'settings-account');
  await expect(page).toHaveURL(/\/settings(?:\?.*)?(#[\w-]+)?$/);

  const localPasswordForm = page.locator('[data-settings-local-password-form]');
  if (requireLocalPasswordSetup) {
    await expect(page.locator('#settings-change-password-form')).toBeVisible();
  }
  if (await localPasswordForm.isVisible().catch(() => false)) {
    // OIDC-only users must complete a step-up re-auth before a local password
    // is committed. Submitting the form posts to
    // /api/v1/users/current/password/step-up, which hands back a same-origin
    // interstitial that bounces to the provider's authorize endpoint with
    // prompt=login + max_age=0. Against the controllable local IdP the round
    // trip runs to completion — provider re-auth, /auth/oidc/callback, then back
    // to Settings. oidc_only mints no recovery code (nothing there can redeem
    // one), so the terminal signal is the enrolled variant of the password
    // section, on /settings, with no reveal staged.
    await expect(page.locator('[data-settings-recovery-code-sso-only]')).toBeVisible();
    await expect(page.locator('form[action="/api/v1/users/current/recovery-code"]')).toHaveCount(0);
    await expect(localPasswordForm).toHaveAttribute('action', '/api/v1/users/current/password/step-up');

    const localPassword = 'LocalStrongPass2';
    await page.locator('#settings-new-password').fill(localPassword);
    await page.locator('#settings-confirm-password').fill(localPassword);
    // The page is already on /settings, so a URL wait would resolve at once;
    // only the enrolled variant asks for the current password.
    // The round trip lands on /settings without a hash, so the enrolled
    // variant is awaited in the DOM first and its card brought up after.
    await Promise.all([
      expect(page.locator('#settings-current-password')).toBeAttached({ timeout: 20_000 }),
      page.locator('[data-settings-local-password-form] button[type="submit"]').click(),
    ]);
    await revealSettingsSection(page, 'settings-account');
    await expect(page.locator('#settings-current-password')).toBeVisible();
    await expect(page).toHaveURL(/\/settings(?:\?.*)?$/);
    expect((await cookieByName(page.context(), 'ovumcy_recovery_code'))?.value ?? '').toBe('');
  } else {
    // "Already set" is confirmed positively, not inferred from the setup form's
    // absence: an enrolled account renders the change-password variant, which
    // posts to the password route and asks for the CURRENT password.
    const changePasswordForm = page.locator('#settings-change-password-form');
    await expect(changePasswordForm).toBeVisible();
    await expect(changePasswordForm).toHaveAttribute('action', '/api/v1/users/current/password');
    await expect(changePasswordForm.locator('#settings-current-password')).toBeVisible();
  }
}

test.describe('Auth: OIDC login entry', () => {
  test.use({ ignoreHTTPSErrors: true });
  test.skip(requiredLane === '' && !oidcEnabled, 'Requires OIDC_ENABLED=true');

  test.afterAll(() => {
    if (requiredLane !== '') {
      expect(requiredLaneRuns, `no test of the ${requiredLane} lane ran`).toBeGreaterThan(0);
    }
  });

  test('shows SSO CTA and falls back to login with safe error UX', async ({ page }) => {
    runOnlyIn('unavailable', lanes.unavailable, 'Requires OIDC_ENABLED=true and no local provider');

    await page.goto('/login');
    await expect(page).toHaveURL(/\/login(?:\?.*)?$/);

    if (loginMode === 'hybrid') {
      await expect(page.locator('#login-form')).toBeVisible();
    } else {
      await expect(page.locator('#login-form')).toHaveCount(0);
      await expect(page.locator('[data-auth-signup-cta]')).toHaveCount(0);
      await expect(page.locator('a[href="/forgot-password"]')).toHaveCount(0);
    }

    const ssoCTA = page.locator('[data-auth-sso-cta]');
    await expect(ssoCTA).toBeVisible();
    await expect(ssoCTA).toContainText(localeText('en', 'auth.login_with_sso'));

    await ssoCTA.click();

    await expect(page).toHaveURL(/\/login$/);
    expectNoSensitiveAuthParams(page.url());
    await expect(page.locator('[data-auth-server-error]')).toContainText(
      'SSO sign-in is currently unavailable.'
    );

    if (loginMode === 'hybrid') {
      await expect(page.locator('#login-form')).toBeVisible();
    } else {
      await expect(page.locator('#login-form')).toHaveCount(0);
    }
  });

  test('hybrid mode refuses a first-time SSO link at the callback and links only from the Settings step-up', async ({
    context,
    page,
  }) => {
    runOnlyIn('hybrid', lanes.hybrid, 'Requires local OIDC provider in hybrid mode');

    const credentials = { email: providerEmail, password: DEFAULT_STRONG_PASSWORD };

    await page.goto('/login');
    await expect(page).toHaveURL(/\/login(?:\?.*)?$/);
    await expect(page.locator('#login-form')).toBeVisible();
    await expect(page.locator('[data-auth-signup-cta]')).toBeVisible();
    await expect(page.locator('a[href="/forgot-password"]')).toBeVisible();
    await expect(page.locator('[data-auth-sso-cta]')).toBeVisible();

    // Establish a local account whose email matches the one the provider
    // asserts. The (issuer, subject) the IdP returns has never been linked, so
    // the first SSO sign-in must NOT auto-link on the asserted email — it has
    // to be refused (d1def85, then #701 closed the confirmation page too).
    await registerOwnerViaUI(page, credentials);
    const inlineRecovery = page.locator('[data-auth-inline-recovery]');
    const recoveryVisible = await expect(inlineRecovery)
      .toBeVisible({ timeout: registrationSettleTimeout })
      .then(() => true)
      .catch(() => false);

    if (recoveryVisible) {
      await expectInlineRegisterRecoveryStep(page);
      await continueFromRecoveryCode(page);
      await completeOnboardingIfPresent(page);
      await expect(page).toHaveURL(/\/dashboard(?:\?.*)?$/);
    } else {
      // providerEmail already exists in the shared e2e DB (for example a prior
      // browser project registered it). The branch stays adaptive because this
      // lane is re-run against a database it does not own, but it may not be
      // entered on a timeout alone: a registration broken for any other reason
      // would silently skip the first half of the flow. Duplicate registration
      // runs the decoy pickup and lands on the neutral /login flash, so pinning
      // that landing proves the precondition this branch claims. The key is the
      // one every unusable pickup produces, so it stays enumeration-safe.
      await expect(page).toHaveURL(/\/login$/);
      await expect(
        page.locator('[data-auth-server-error][data-error-key="auth.error.post_register_signin"]')
      ).toBeVisible();
      await loginViaUI(page, credentials);
      await completeOnboardingIfPresent(page);
      await expect(page).toHaveURL(/\/dashboard(?:\?.*)?$/);
    }

    await clickSignOut(page);
    await expect(page.locator('#confirm-modal')).toBeVisible();
    await page.locator('#confirm-modal-accept').click();
    await expect(page).toHaveURL(/\/login(?:\?.*)?$/);
    expectNoSensitiveAuthParams(page.url());

    // First SSO sign-in: the verified email matches the existing local account
    // but the (issuer, subject) has never been linked. The callback REFUSES —
    // linking is a permanent, password-change-weight binding and may only be
    // authorised by a factor verified now, which an unauthenticated page
    // cannot do (issue #701). So the browser lands back on /login carrying the
    // refusal flash, never on a password-confirmation page and never on the
    // dashboard. The flash is the same one an address with no account gets, so
    // it does not reveal that the email holds an account (WEB-360).
    await page.locator('[data-auth-sso-cta]').click();
    await expect(
      page.locator(
        '[data-auth-server-error][data-error-key="auth.error.sso_sign_in_unavailable"]',
      ),
    ).toBeVisible();
    await expect(page.locator('[data-auth-server-error]')).toContainText(
      localeText('en', 'auth.error.sso_sign_in_unavailable'),
    );
    await expect(page).toHaveURL(/\/login$/);
    expectNoSensitiveAuthParams(page.url());
    await expect(page.locator('#login-form')).toBeVisible();
    // No session was issued, and no pending-link cookie was minted — WEB-77
    // removed the public link-confirm route and the cookie it used to read
    // entirely, so there is nothing left for a browser to be handed off to.
    expect(await cookieByName(context, 'ovumcy_auth')).toBeFalsy();
    expect(await cookieByName(context, 'ovumcy_oidc_link_confirm')).toBeFalsy();

    // The link is made from an authenticated session instead, so sign in with
    // the account's existing method first.
    await loginViaUI(page, credentials);
    await completeOnboardingIfPresent(page);
    await expect(page).toHaveURL(/\/dashboard(?:\?.*)?$/);

    await openSettingsSection(page, 'settings-account');
    await expect(page).toHaveURL(/\/settings(?:\?.*)?(#[\w-]+)?$/);

    const linkIdentityForm = page.locator('form[data-oidc-link-form]');
    await expect(linkIdentityForm).toBeVisible();
    await expect(linkIdentityForm).toHaveAttribute(
      'action',
      '/api/v1/users/current/oidc/link/step-up',
    );
    await expect(linkIdentityForm.locator('button[type="submit"]')).toContainText(
      localeText('en', 'settings.oidc_link.button'),
    );

    // Submitting the card posts to the step-up, which hands back a same-origin
    // interstitial (the settings CSP pins form-action to 'self') that bounces
    // to the provider's authorize endpoint with prompt=login + max_age. The
    // callback links nothing: it parks the returned identity and lands on the
    // confirmation page, and only that page's CSRF-protected confirm writes the
    // link and 303s back to /settings. The terminal signal is the success
    // flash, not the URL: the flow starts and ends on /settings, so a URL wait
    // would be satisfied before it began.
    // Caveat on what this proves: the local IdP keeps no login session of its
    // own and ignores prompt=login, so the lane covers the round trip and the
    // persisted link — the app's freshness gate itself (reauthClaimsFresh over
    // auth_time, never iat) is covered by unit tests against forged claims.
    // The provider re-authentication proves control of the identity being
    // bound, not of this account, so the start also asks for the account's
    // current password.
    await linkIdentityForm.locator('#settings-oidc-link-password').fill(credentials.password);
    await linkIdentityForm.locator('button[type="submit"]').click();
    const confirmLinkForm = page.locator('form[data-oidc-link-confirm-form]');
    await expect(confirmLinkForm).toBeVisible({ timeout: 20_000 });
    await expect(page).toHaveURL(/\/settings\/oidc\/link$/);
    await expect(page.locator('[data-oidc-link-confirm-issuer]')).not.toBeEmpty();
    await expect(
      page.locator('[data-oidc-link-confirm-email], [data-oidc-link-confirm-subject]'),
    ).not.toBeEmpty();
    await confirmLinkForm.locator('button[type="submit"]').click();
    await expect(
      page.locator(
        '[data-flash-key="settings.success.oidc_identity_linked"][data-flash-status="success"]',
      ),
    ).toBeVisible({ timeout: 20_000 });
    await expect(page.locator('[data-flash-status="success"]')).toContainText(
      localeText('en', 'settings.success.oidc_identity_linked'),
    );
    await expect(page).toHaveURL(/\/settings(?:\?.*)?$/);
    expectNoSensitiveAuthParams(page.url());

    // The identity is now linked: a second SSO sign-in authenticates straight
    // through without any confirmation prompt.
    await clickSignOut(page);
    await expect(page.locator('#confirm-modal')).toBeVisible();
    await page.locator('#confirm-modal-accept').click();
    await expect(page).toHaveURL(/\/login(?:\?.*)?$/);

    await page.locator('[data-auth-sso-cta]').click();
    await completeOnboardingIfPresent(page);
    await expect(page).toHaveURL(/\/dashboard(?:\?.*)?$/);
    await expect(page.locator('[data-header-settings-link]')).toBeVisible();

    // Unlink it again from Settings: the current password plus a confirmation,
    // and the account keeps its password as a way in. The removal revokes every
    // earlier session and re-issues this one, so the browser stays signed in.
    await openSettingsSection(page, 'settings-account');
    const unlinkForm = page.locator('form[data-oidc-unlink-form]').first();
    await expect(unlinkForm).toBeVisible();
    await unlinkForm.locator('input[name="password"][type="password"]').fill(credentials.password);
    await unlinkForm.locator('button[type="submit"]').click();
    await expect(page.locator('#confirm-modal')).toBeVisible();
    await page.locator('#confirm-modal-accept').click();
    await expect(
      page.locator(
        '[data-flash-key="settings.success.oidc_identity_unlinked"][data-flash-status="success"]',
      ),
    ).toBeVisible({ timeout: 20_000 });
    expectNoSensitiveAuthParams(page.url());

    // With the link gone, SSO for that provider account is refused again
    // rather than signing in.
    await clickSignOut(page);
    await expect(page.locator('#confirm-modal')).toBeVisible();
    await page.locator('#confirm-modal-accept').click();
    await expect(page).toHaveURL(/\/login(?:\?.*)?$/);
    await page.locator('[data-auth-sso-cta]').click();
    await expect(
      page.locator(
        '[data-auth-server-error][data-error-key="auth.error.sso_sign_in_unavailable"]',
      ),
    ).toBeVisible();
    expect(await cookieByName(context, 'ovumcy_auth')).toBeFalsy();
  });

  // Runs before the oidc_only tests below: it is the one that provisions the
  // provider account, so its sign-in is the first-time, unlinked one. Hybrid
  // mode is excluded because its test above links this identity first.
  test('first-time SSO sign-in reads the email from UserInfo when the ID token has none', async ({
    page,
    context,
  }) => {
    runOnlyIn(
      'userinfo',
      lanes.userinfo,
      'Requires local OIDC provider, oidc_only mode, auto-provision, and OIDC_TEST_PROVIDER_EMAIL_CLAIMS=userinfo',
    );

    const appURLs: string[] = [];
    page.on('framenavigated', (frame) => {
      if (frame === page.mainFrame() && (!providerIssuer || !frame.url().startsWith(providerIssuer))) {
        appURLs.push(frame.url());
      }
    });

    // A retry after an attempt that already provisioned the account signs in
    // as a linked identity, which never asks UserInfo; the count keeps that
    // from passing. Other spec files share the mock, so it is a lower bound.
    const userInfoAnswers = async () =>
      ((await (await page.request.get(`${providerIssuer}/__e2e/userinfo-answers`)).json()) as { count: number }).count;
    const answersBefore = await userInfoAnswers();

    await page.goto('/login');
    await page.locator('[data-auth-sso-cta]').click();
    await completeOnboardingIfPresent(page);
    await expect(page).toHaveURL(/\/dashboard(?:\?.*)?$/);
    expect(await cookieByName(context, 'ovumcy_auth')).toBeTruthy();
    expect(await userInfoAnswers()).toBeGreaterThan(answersBefore);

    const emailForms = [providerEmail, encodeURIComponent(providerEmail)].map((form) => form.toLowerCase());
    for (const url of appURLs) {
      for (const form of emailForms) {
        expect(url.toLowerCase()).not.toContain(form);
      }
      // A query-mode callback carries code and state by design; every other
      // app URL must carry no auth parameter at all.
      if (new URL(url).pathname !== '/auth/oidc/callback') {
        expectNoSensitiveAuthParams(url);
      }
    }
  });

  test('oidc_only auto-provision enables a local password', async ({ page }) => {
    runOnlyIn(
      'oidc_only',
      provisioningProvider,
      'Requires local OIDC provider, oidc_only mode, and auto-provision',
    );

    await signInViaOIDCOnlyAndEnableLocalPassword(page, { requireLocalPasswordSetup: true });
  });

  test('oidc_only provider logout bridge works when provider logout is enabled', async ({
    page,
  }) => {
    runOnlyIn(
      'oidc_only',
      lanes.oidc_only,
      'Requires local OIDC provider, oidc_only mode, auto-provision, and provider/auto logout mode',
    );

    let providerLogoutSeen = false;
    page.on('request', (request) => {
      if (providerIssuer && request.url().startsWith(`${providerIssuer}/logout`)) {
        providerLogoutSeen = true;
      }
    });

    // The setup test above ran first and already enrolled this provider
    // account's local password, so the setup form is gone by now — this test's
    // own subject is the logout bridge, not the enrollment.
    await signInViaOIDCOnlyAndEnableLocalPassword(page, { requireLocalPasswordSetup: false });

    await clickSignOut(page);
    await expect(page.locator('#confirm-modal')).toBeVisible();
    await page.locator('#confirm-modal-accept').click();
    await expect(page).toHaveURL(/\/login(?:\?.*)?$/);
    expectNoSensitiveAuthParams(page.url());
    await expect(page.locator('[data-auth-sso-cta]')).toBeVisible();
    await expect(page.locator('#login-form')).toHaveCount(0);
    await expect.poll(() => providerLogoutSeen).toBe(true);
  });
});

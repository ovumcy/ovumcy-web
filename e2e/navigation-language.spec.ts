import { at } from './support/defined';
import { expect, test, type Page } from './support/fixtures';
import {
  completeOnboardingIfPresent,
  continueFromRecoveryCode,
  createCredentials,
  expectInlineRegisterRecoveryStep,
  loginViaUI,
  logoutViaAPI,
  readRecoveryCode,
  registerOwnerViaUI,
} from './support/auth-helpers';
import { saveSettingsLanguage, switchPublicLanguage } from './support/language-helpers';
import { assertNoHorizontalOverflow } from './support/mobile-layout-helpers';
import { openSettingsSection, revealSettingsSection } from './support/settings-section-helpers';
import { localeText, SUPPORTED_LOCALES, type Locale } from './support/locale-helpers';

// This spec's subject IS the localization, so rendered copy is asserted here on
// purpose — but every expected string comes from the catalogue the app ships
// (`internal/i18n/locales/*.json`), never re-typed per language. Elements are
// still addressed structurally (`[data-title-key]`, `[data-nav-link]`,
// `label[for=…]`), so a copy change syncs itself and a selector change fails
// loudly instead of silently matching nothing.
async function expectPageTitle(page: Page, locale: Locale, key: string): Promise<void> {
  const title = page.locator(`h1[data-title-key="${key}"]`);
  await expect(title).toBeVisible();
  await expect(title).toContainText(localeText(locale, key));
}

async function expectNavLink(page: Page, locale: Locale, hook: string, key: string): Promise<void> {
  const link = page.locator(`[data-nav-link="${hook}"]`).first();
  await expect(link).toHaveAttribute('data-nav-link-key', key);
  await expect(link).toHaveText(localeText(locale, key));
}

async function expectFieldLabel(
  page: Page,
  locale: Locale,
  fieldID: string,
  key: string
): Promise<void> {
  await expect(page.locator(`label[for="${fieldID}"]`)).toHaveText(localeText(locale, key));
}

async function registerAndReachDashboard(page: Page, prefix: string): Promise<{ email: string; password: string }> {
  const creds = createCredentials(prefix);

  await registerOwnerViaUI(page, creds);
  await expectInlineRegisterRecoveryStep(page);

  await readRecoveryCode(page);
  await continueFromRecoveryCode(page);
  await completeOnboardingIfPresent(page);

  await page.goto('/dashboard');
  await expect(page).toHaveURL(/\/dashboard$/);

  return creds;
}

async function expectDateFieldVisible(page: Page, fieldID: string): Promise<void> {
  const root = page.locator(`[data-date-field-id="${fieldID}"]`);
  await expect(root.locator('[data-date-field-part="day"]')).toBeVisible();
  await expect(root.locator('[data-date-field-part="month"]')).toBeVisible();
  await expect(root.locator('[data-date-field-part="year"]')).toBeVisible();
}

test.describe('Navigation and language switch', () => {
  test('unauthenticated user is redirected from protected routes to /login', async ({ page }) => {
    const protectedRoutes = ['/dashboard', '/calendar', '/stats', '/settings'];

    for (const route of protectedRoutes) {
      await page.goto(route);
      await expect(page).toHaveURL(/\/login$/);
    }
  });

  test('logo routes to /login when signed out and to /dashboard when signed in', async ({ page }) => {
    await page.goto('/login');
    await page.locator('a.brand-mark').click();
    await expect(page).toHaveURL(/\/login$/);

    await registerAndReachDashboard(page, 'nav-logo');
    await page.goto('/calendar');
    await expect(page).toHaveURL(/\/calendar(?:\?.*)?$/);

    await page.locator('a.brand-mark').click();
    await expect(page).toHaveURL(/\/dashboard$/);
  });

  test('public language switch on login page toggles EN/ES/RU/FR/DE/IT and persists after reload', async ({ page }) => {
    await page.goto('/login');
    await expect(page).toHaveURL(/\/login(?:\?.*)?$/);

    // Drive every supported locale from one list instead of a copy-pasted block
    // per language: a seventh locale is covered the day `SUPPORTED_LOCALES`
    // grows, and no expected string is typed into this file.
    for (const locale of SUPPORTED_LOCALES) {
      await switchPublicLanguage(page, locale);
      await expect(page).toHaveURL(/\/login$/);
      await expect(page.locator('html')).toHaveAttribute('lang', locale);
      await expectPageTitle(page, locale, 'auth.login_title');
      await expectFieldLabel(page, locale, 'login-email', 'auth.email');

      await page.reload();
      await expect(page.locator('html')).toHaveAttribute('lang', locale);
      await expectPageTitle(page, locale, 'auth.login_title');
      await expectFieldLabel(page, locale, 'login-email', 'auth.email');
    }
  });

  test('the language control is one compact, keyboard-operable menu that names the active language', async ({
    page,
  }) => {
    await page.setViewportSize({ width: 375, height: 812 });
    await page.goto('/login');

    const menu = page.locator('[data-language-switch-form] [data-language-menu]');
    const summary = menu.locator('summary');
    await expect(menu).not.toHaveAttribute('open', '');
    // Closed: the options are not rendered, so the header row stays one control.
    await expect(page.locator('[data-language-switch-option]').first()).toBeHidden();
    await assertNoHorizontalOverflow(page);

    await expect(summary).toHaveAttribute('aria-label', /: English$/);
    await expect(summary).toHaveAttribute(
      'aria-label',
      new RegExp(`^${localeText('en', 'lang.switch')}:`)
    );

    await summary.focus();
    await page.keyboard.press('Enter');
    await expect(menu).toHaveAttribute('open', '');
    await expect(page.locator('[data-language-switch-option="en"]')).toHaveAttribute(
      'aria-pressed',
      'true'
    );
    await assertNoHorizontalOverflow(page);

    await page.keyboard.press('Escape');
    await expect(menu).not.toHaveAttribute('open', '');
    await expect(summary).toBeFocused();

    await summary.click();
    await page.mouse.click(5, 400);
    await expect(menu).not.toHaveAttribute('open', '');

    await switchPublicLanguage(page, 'ru');
    await expect(summary).toHaveAttribute('aria-label', /: Русский$/);
  });

  test('language switch while logged in keeps current page and translates navigation/settings', async ({
    page,
  }) => {
    await registerAndReachDashboard(page, 'nav-lang-auth');

    await openSettingsSection(page, 'settings-interface');
    await expect(page).toHaveURL(/\/settings(#[\w-]+)?$/);

    await expect(page.locator('[data-settings-interface-form]')).toBeVisible();

    for (const locale of SUPPORTED_LOCALES) {
      await saveSettingsLanguage(page, locale);
      // A language change reloads to the Interface card.
      await expect(page).toHaveURL(/\/settings(#settings-interface(-status)?)?$/);
      await expect(page.locator('html')).toHaveAttribute('lang', locale);
      await expectPageTitle(page, locale, 'settings.title');
      await expectNavLink(page, locale, 'today', 'nav.today');

      // The segmented date fields must survive every locale — the browser-native
      // date control is deliberately not used, so a locale that broke the
      // segmented field would silently lose the whole control. A wide screen
      // shows one card at a time, so each field's card is selected first.
      await revealSettingsSection(page, 'settings-cycle');
      await expectDateFieldVisible(page, 'settings-last-period-start');
      await revealSettingsSection(page, 'settings-data');
      await expectDateFieldVisible(page, 'export-from');
      await expectDateFieldVisible(page, 'export-to');
      await expect(page.locator('[data-date-field-id="export-from"] [data-date-field-open]')).toBeVisible();
      await expect(page.locator('[data-date-field-id="export-to"] [data-date-field-open]')).toBeVisible();
    }

    // The saved preference survives a reload, not just the htmx swap that set it.
    const lastLocale = at(SUPPORTED_LOCALES, -1);
    await page.reload();
    await expect(page.locator('html')).toHaveAttribute('lang', lastLocale);
    await expectPageTitle(page, lastLocale, 'settings.title');
  });

  // The one place layout is measured in a language other than English.
  //
  // A translated string is not the same length as its source — de and fr run
  // routinely half again as long as en — so a label that fits its control in
  // English can push a row past the viewport in another language. Every other
  // layout measurement in this suite runs in the default locale, which means
  // that whole class was invisible: the language specs asserted the TEXT and
  // the mobile specs asserted the BOX, and nothing asserted the text inside
  // the box.
  //
  // Language is switched at desktop width because the settings sections are
  // disclosures on a phone and the interface form sits inside a folded one.
  // The resize is what folds them: the module listens to the same media query.
  test('every locale fits a 390px viewport, folded and unfolded', async ({ page }) => {
    await registerAndReachDashboard(page, 'nav-lang-overflow');

    for (const locale of SUPPORTED_LOCALES) {
      await page.setViewportSize({ width: 1280, height: 900 });
      await page.goto('/settings');
      await saveSettingsLanguage(page, locale);
      await expect(page.locator('html')).toHaveAttribute('lang', locale);

      await page.setViewportSize({ width: 390, height: 844 });
      await page.goto('/settings');

      // Folded: the summary rows, the section index and the tab bar.
      await assertNoHorizontalOverflow(page);

      // Unfolded: the labels, inputs and save rows a folded card hides. Without
      // this half the test would measure ten headings and call the page safe.
      const cycle = page.locator('#settings-cycle');
      await expect(cycle).toHaveJSProperty('open', false);
      await cycle.locator('summary').click();
      await expect(cycle).toHaveJSProperty('open', true);
      await assertNoHorizontalOverflow(page);

      await page.goto('/dashboard');
      await assertNoHorizontalOverflow(page);
    }
  });

  test('the language saved in settings survives a sign-out and a cleared cookie jar', async ({
    page,
  }) => {
    const creds = await registerAndReachDashboard(page, 'nav-lang-account');

    await page.goto('/settings');
    await expect(page).toHaveURL(/\/settings(#[\w-]+)?$/);
    await saveSettingsLanguage(page, 'ru');
    await expect(page.locator('html')).toHaveAttribute('lang', 'ru');

    await logoutViaAPI(page);

    // Clearing the jar is the whole point: it takes the ovumcy_lang cookie with
    // the session, so the next sign-in can only render Russian if the account
    // itself carries the preference. The login page is the anchor that the jar
    // really is empty — it comes back in the default language.
    await page.context().clearCookies();

    await page.goto('/login');
    await expect(page.locator('html')).toHaveAttribute('lang', 'en');
    await expectPageTitle(page, 'en', 'auth.login_title');

    await loginViaUI(page, creds);
    await expect(page).toHaveURL(/\/dashboard(?:\?.*)?$/);
    await expect(page.locator('html')).toHaveAttribute('lang', 'ru');
    await expectPageTitle(page, 'ru', 'nav.today');
    await expectNavLink(page, 'ru', 'today', 'nav.today');
  });

  test('direct /recovery-code access without valid recovery context is blocked', async ({ page }) => {
    await page.goto('/recovery-code');
    await expect(page).toHaveURL(/\/login$/);

    const creds = await registerAndReachDashboard(page, 'nav-recovery-guard');
    await logoutViaAPI(page);
    await loginViaUI(page, creds);
    await expect(page).toHaveURL(/\/dashboard(?:\?.*)?$/);

    await page.goto('/recovery-code');

    await expect(page).toHaveURL(/\/dashboard(?:\?.*)?$/);
    await expect(page.locator('#recovery-code')).toHaveCount(0);
  });
});

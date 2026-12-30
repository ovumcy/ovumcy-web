import { expect, test, type Locator, type Page } from './support/fixtures';
import {
  apiOriginHeader,
  clickSignOut,
  completeOnboardingIfPresent,
  continueFromRecoveryCode,
  createCredentials,
  loginViaUI,
  readRecoveryCode,
  registerOwnerViaUI,
} from './support/auth-helpers';
import { acceptConfirmDialog, cancelConfirmDialog } from './support/confirm-dialog-helpers';
import { dashboardSaveForm, pinDashboardClock } from './support/dashboard-helpers';
import { fillDateField } from './support/date-field-helpers';
import { localeText } from './support/locale-helpers';
import { ensureNotesFieldVisible } from './support/note-helpers';
import { openSettingsSection } from './support/settings-section-helpers';
import { registerAndOnboardWithStartDaysAgo, shiftISODate, todayISOFromDashboard } from './support/stats-helpers';

/**
 * Text typed beside a control the owner presses stays where it was typed; a
 * question comes only where the page is left and the text would go with it.
 */

const HOOK = 'https://hooks.example.test/typed';

const createForm = (page: Page): Locator => page.locator('[data-symptom-create-form]');
const newName = (page: Page): Locator => createForm(page).locator('input[name="name"]');
const webhookURL = (page: Page): Locator => page.locator('input[name="webhook_url"]');
const addForm = (page: Page): Locator => page.locator('[data-egress-cycle-day-add]');
const updateForms = (page: Page): Locator => page.locator('[data-egress-cycle-day-update]');
const insights = (page: Page): Locator => page.locator('[data-nav-link="insights"]:visible').first();
const dialog = (page: Page): Locator => page.locator('#confirm-modal');

async function addSymptom(page: Page, name: string): Promise<void> {
  await newName(page).fill(name);
  await createForm(page).locator('button[type="submit"]').click();
  await expect(page.locator(`[data-custom-symptom-row][data-symptom-name="${name}"]`)).toBeVisible();
}

async function addReminder(page: Page, day: string, label: string): Promise<void> {
  const before = await updateForms(page).count();
  await addForm(page).locator('input[name="cycle_day"]').fill(day);
  await addForm(page).locator('input[name="label"]').fill(label);
  await addForm(page).locator('button[type="submit"]').click();
  await expect(updateForms(page)).toHaveCount(before + 1);
}

/** Every value the page left in the browser's storage and address. */
const leftBehind = (page: Page): Promise<string> =>
  page.evaluate(() => JSON.stringify([{ ...window.localStorage }, { ...window.sessionStorage }, document.cookie, window.location.href]));

/**
 * Presses `button` and waits for the whole answer to the PATCH that press sent.
 * The page looks saved from the moment the request leaves: the Save button is
 * disabled and the failure notice is gone. Left before the answer, Settings can
 * drop the save, and the dashboard still asks.
 */
async function pressAndAwaitSave(page: Page, button: Locator, path: string): Promise<void> {
  const [request] = await Promise.all([
    page.waitForRequest((candidate) => candidate.method() === 'PATCH' && new URL(candidate.url()).pathname === path),
    button.click(),
  ]);
  const response = await request.response();
  expect(response?.status(), `PATCH ${path}`).toBe(200);
  await response?.finished();
}

function countBrowserPrompts(page: Page): () => number {
  let prompts = 0;
  page.on('dialog', (prompt) => {
    prompts += 1;
    void prompt.accept();
  });
  return () => prompts;
}

test.describe('Settings keeps text typed beside another control', () => {
  test('a new symptom name and icon stay when another symptom is hidden, restored or renamed', async ({ page }) => {
    test.slow();
    await registerAndOnboardWithStartDaysAgo(page, 'typed-symptom', 40);
    await openSettingsSection(page, 'settings-symptoms');
    await addSymptom(page, 'First');

    await newName(page).fill('Half typed');
    const icon = createForm(page).locator('[data-icon-option]').nth(3);
    await icon.click();
    const picked = (await icon.getAttribute('data-icon-option')) as string;

    const kept = async (): Promise<void> => {
      await expect(newName(page)).toHaveValue('Half typed');
      await expect(createForm(page).locator('[data-icon-value]')).toHaveValue(picked);
      await expect(createForm(page).locator(`[data-icon-option="${picked}"]`)).toHaveAttribute('aria-pressed', 'true');
      await expect(createForm(page).locator('[data-symptom-name-count]')).toContainText('10');
      await expect(dialog(page)).toBeHidden();
    };

    await page.locator('form[hx-delete^="/api/v1/symptoms/"] button').click();
    await expect(page.locator('form[hx-post$="/restore"]')).toBeVisible();
    await kept();
    await page.locator('form[hx-post$="/restore"] button').click();
    await expect(page.locator('form[hx-delete^="/api/v1/symptoms/"]')).toBeVisible();
    await kept();

    const row = page.locator('[data-symptom-edit-form]');
    await row.locator('input[name="name"]').fill('Renamed');
    await row.locator('button[type="submit"]').click();
    await expect(page.locator('[data-custom-symptom-row][data-symptom-name="Renamed"]')).toBeVisible();
    await kept();

    // An edited name of an existing symptom stays while a new one is added.
    await row.locator('input[name="name"]').fill('Edited, not saved');
    await createForm(page).locator('button[type="submit"]').click();
    await expect(page.locator('[data-custom-symptom-row]')).toHaveCount(2);
    await expect(page.locator('[data-symptom-edit-form] input[name="name"]').filter({ visible: true }).and(page.locator('[value="Renamed"]'))).toHaveValue('Edited, not saved');
    await expect(newName(page)).toHaveValue('');
  });

  test('a notification address and an edited reminder stay when reminders are added and removed', async ({ page }) => {
    test.slow();
    await registerAndOnboardWithStartDaysAgo(page, 'typed-egress', 40);
    await openSettingsSection(page, 'settings-egress');

    await webhookURL(page).fill(HOOK);
    await addReminder(page, '5', 'saved one');
    await expect(webhookURL(page)).toHaveValue(HOOK);
    await expect(addForm(page).locator('input[name="label"]')).toHaveValue('');

    const edited = updateForms(page).first();
    await edited.locator('input[name="label"]').fill('edited label');
    await edited.locator('select[name="remind_at_hour"]').selectOption('17');
    await edited.locator('input[name="send_label"]').check();
    await addReminder(page, '7', 'second');
    await expect(edited.locator('input[name="label"]')).toHaveValue('edited label');
    await expect(edited.locator('select[name="remind_at_hour"]')).toHaveValue('17');
    await expect(edited.locator('input[name="send_label"]')).toBeChecked();
    await expect(webhookURL(page)).toHaveValue(HOOK);

    await page.locator('[data-egress-cycle-day-remove] button').last().click();
    await acceptConfirmDialog(page);
    await expect(updateForms(page)).toHaveCount(1);
    await expect(edited.locator('input[name="label"]')).toHaveValue('edited label');
    await expect(webhookURL(page)).toHaveValue(HOOK);
    expect(await leftBehind(page), 'the address is kept in the page alone').not.toContain('hooks.example.test');
  });

  test('a typed profile name asks before a link and before sign-out, and only then', async ({ page }) => {
    test.slow();
    await registerAndOnboardWithStartDaysAgo(page, 'typed-profile', 40);
    const prompts = countBrowserPrompts(page);
    await openSettingsSection(page, 'settings-account');
    const name = page.locator('input[name="display_name"]');
    await name.fill('Typed name');

    await insights(page).click();
    await expect(dialog(page)).toContainText(localeText('en', 'settings.draft.unsaved_prompt'));
    await cancelConfirmDialog(page);
    await expect(name).toHaveValue('Typed name');
    await expect(page).toHaveURL(/\/settings/);

    // A name the server refuses is not saved: the answer is a 200 with the error.
    await name.fill('Typed <name');
    await page.locator('form[data-settings-typed-form]', { has: name }).locator('button[type="submit"]').click();
    await expect(page.locator('#settings-profile-status .status-error')).toBeVisible();
    await insights(page).click();
    await expect(dialog(page)).toContainText(localeText('en', 'settings.draft.unsaved_prompt'));
    await cancelConfirmDialog(page);
    await name.fill('Typed name');

    // Another control of the page is no way out.
    await openSettingsSection(page, 'settings-symptoms');
    await addSymptom(page, 'Beside');
    await expect(dialog(page)).toBeHidden();
    await expect(name).toHaveValue('Typed name');

    // Both questions of the sign-out: the second one still keeps the text.
    await clickSignOut(page);
    await acceptConfirmDialog(page);
    await expect(dialog(page)).toContainText(localeText('en', 'auth.confirm_logout'));
    await cancelConfirmDialog(page);
    await expect(name).toHaveValue('Typed name');

    await insights(page).click();
    await acceptConfirmDialog(page);
    await expect(page).toHaveURL(/\/stats/);
    expect(prompts(), 'the browser does not ask a second time').toBe(0);

    await page.goto('/settings');
    await openSettingsSection(page, 'settings-account');
    await name.fill('Saved name');
    await name.press('Enter');
    await expect(page.locator('#settings-profile-status .status-ok')).toBeVisible();
    await insights(page).click();
    await expect(page).toHaveURL(/\/stats/);
    expect(prompts()).toBe(0);
  });

  test('a date edited while the previous save runs stays unsaved and savable', async ({ page }) => {
    test.slow();
    await registerAndOnboardWithStartDaysAgo(page, 'typed-inflight', 40);
    await openSettingsSection(page, 'settings-cycle');
    const field = page.locator('#settings-cycle #settings-last-period-start');
    const save = page.locator('[data-settings-cycle-save]');
    const shown = await field.inputValue();
    const first = shiftISODate(shown, -1);
    const second = shiftISODate(shown, -2);

    let release = (): void => undefined;
    const held = new Promise<void>((resolve) => (release = resolve));
    let requests = 0;
    await page.route('**/api/v1/users/current/cycle', async (route) => {
      requests += 1;
      if (requests === 1) {
        await held;
      }
      await route.fallback();
    });

    await fillDateField(field, first);
    await save.click();
    await expect.poll(() => requests).toBe(1);
    await fillDateField(field, second);
    release();
    await expect(page.locator('#settings-cycle-status .status-ok')).toBeVisible();
    await expect(field).toHaveValue(second);
    // The edit enables the button while the save still runs.
    await expect(save).not.toHaveAttribute('aria-busy', 'true');
    await expect(save).toBeEnabled();

    await insights(page).click();
    await expect(dialog(page)).toContainText(localeText('en', 'settings.draft.unsaved_prompt'));
    await cancelConfirmDialog(page);
    await pressAndAwaitSave(page, save, '/api/v1/users/current/cycle');
    expect(requests).toBe(2);
    await expect(save).not.toHaveAttribute('aria-busy', 'true');
    await expect(save).toBeDisabled();
    await page.reload();
    await expect(field).toHaveValue(second);
  });

  test('typed Settings text raises the browser prompt on a reload', async ({ page }) => {
    await registerAndOnboardWithStartDaysAgo(page, 'typed-reload', 40);
    const prompts = countBrowserPrompts(page);
    await openSettingsSection(page, 'settings-egress');
    await page.reload();
    expect(prompts(), 'an untouched page asks nothing').toBe(0);
    await openSettingsSection(page, 'settings-egress');
    await webhookURL(page).fill(HOOK);
    await page.reload();
    expect(prompts()).toBe(1);
  });
});

test.describe('changing the language during onboarding', () => {
  async function openOnboarding(page: Page, prefix: string): Promise<void> {
    await registerOwnerViaUI(page, createCredentials(prefix));
    await readRecoveryCode(page);
    await continueFromRecoveryCode(page);
    await page.waitForURL(/onboarding/);
  }

  async function switchLanguage(page: Page, language: string): Promise<void> {
    await page.locator('[data-language-menu] summary').click();
    await page.locator(`[data-language-switch-option="${language}"]`).click();
    await expect(page.locator('html')).toHaveAttribute('lang', language);
  }

  test('keeps the chosen date and the answers of the second step', async ({ page }) => {
    test.slow();
    await openOnboarding(page, 'typed-onboarding');
    await page.locator('[data-onboarding-shortcut="yesterday"]').click();
    const date = await page.locator('#last-period-start').inputValue();
    expect(date).toMatch(/^\d{4}-\d{2}-\d{2}$/);

    await switchLanguage(page, 'de');
    await expect(page.locator('#last-period-start')).toHaveValue(date);
    await expect(page.locator('[data-onboarding-panel="1"] h1')).toHaveText(localeText('de', 'onboarding.step1.title'));
    await expect(page.locator('[data-onboarding-shortcut="yesterday"]')).toHaveText(localeText('de', 'onboarding.step1.yesterday'));
    expect(await leftBehind(page), 'a period date is never left in the browser').not.toContain(date);

    await page.locator('[data-onboarding-step1-submit]').click();
    const second = page.locator('[data-onboarding-panel="2"]');
    await expect(second).toBeVisible();
    await page.locator('[data-range-step="1"][data-range-step-target="cycle-length"]').click();
    const cycle = await page.locator('#cycle-length').inputValue();
    await second.locator('input[name="irregular_cycle"]').setChecked(true, { force: true });
    await second.locator('input[name="usage_goal"][value="trying_to_conceive"]').setChecked(true, { force: true });

    await switchLanguage(page, 'fr');
    await expect(second).toBeVisible();
    await expect(second.locator('h1')).toHaveText(localeText('fr', 'onboarding.step2.title'));
    await expect(page.locator('#cycle-length')).toHaveValue(cycle);
    await expect(second.locator('input[name="irregular_cycle"]')).toBeChecked();
    await expect(second.locator('input[name="usage_goal"][value="trying_to_conceive"]')).toBeChecked();

    await second.locator('[data-onboarding-step2-submit]').click();
    await expect(page).toHaveURL(/\/dashboard/);
    await page.goto('/settings');
    await expect(page.locator('html')).toHaveAttribute('lang', 'fr');
    await openSettingsSection(page, 'settings-cycle');
    await expect(page.locator('input[name="cycle_length"]')).toHaveValue(cycle);
    await expect(page.locator('input[name="last_period_start"]').first()).toHaveValue(date);
  });

  test('a failed switch keeps the page and says so', async ({ browserErrors, page }) => {
    browserErrors.allow(
      /^console\.error: Failed to load resource: the server responded with a status of 503/,
      'this test refuses the language change, and the browser logging that answer is the behaviour under test'
    );
    await openOnboarding(page, 'typed-onb-fail');
    await page.locator('[data-onboarding-shortcut="yesterday"]').click();
    const date = await page.locator('#last-period-start').inputValue();
    await page.route('**/lang', (route) => route.fulfill({ status: 503, body: '' }));
    await page.locator('[data-language-menu] summary').click();
    await page.locator('[data-language-switch-option="de"]').click();
    await expect(page.getByText(localeText('en', 'common.error.request_failed'))).toBeVisible();
    await expect(page.locator('#last-period-start')).toHaveValue(date);
  });
});

test('a note typed right before a quick sign-out is stored', async ({ page }) => {
  test.slow();
  const credentials = createCredentials('typed-signout');
  await registerOwnerViaUI(page, credentials);
  await readRecoveryCode(page);
  await continueFromRecoveryCode(page);
  await completeOnboardingIfPresent(page);
  const today = await todayISOFromDashboard(page);
  countBrowserPrompts(page);
  const notes = await ensureNotesFieldVisible(page, '#today-notes');
  await notes.fill('typed, then signed out');
  await clickSignOut(page);
  await acceptConfirmDialog(page);
  await expect(page).toHaveURL(/\/login/);

  await loginViaUI(page, credentials);
  await expect(page).toHaveURL(/\/dashboard/);
  const day = await page.request.get(`/api/v1/days/${today}`, {
    headers: { Accept: 'application/json', ...apiOriginHeader(page) },
  });
  expect(((await day.json()) as { notes: string }).notes).toBe('typed, then signed out');
});

test('the dashboard asks before leaving once the server keeps refusing the save', async ({ browserErrors, page }) => {
  test.slow();
  browserErrors.allow(
    /^console\.error: Failed to load resource: the server responded with a status of 503/,
    'this test refuses the saves, and the browser logging that answer is the behaviour under test'
  );
  await registerAndOnboardWithStartDaysAgo(page, 'typed-dashboard', 10);
  const today = await todayISOFromDashboard(page);
  await pinDashboardClock(page);
  await page.goto('/dashboard');
  const prompts = countBrowserPrompts(page);
  const notes = await ensureNotesFieldVisible(page, '#today-notes');
  let refusing = true;
  let refused = 0;
  await page.route(`**/api/v1/days/${today}*`, async (route) => {
    if (route.request().method() === 'PATCH' && refusing) {
      refused += 1;
      await route.fulfill({ status: 503, body: '' });
      return;
    }
    await route.fallback();
  });

  await notes.fill('refused twice');
  await expect(page.locator('[data-day-save-failed]')).toBeVisible();
  await page.locator('[data-day-save-retry]').click();
  await expect.poll(() => refused).toBe(2);
  await expect(page.locator('[data-day-save-failed]')).toBeVisible();

  await insights(page).click();
  await expect(dialog(page)).toContainText(localeText('en', 'dashboard.unsaved_prompt'));
  await cancelConfirmDialog(page);
  await expect(page).toHaveURL(/\/dashboard/);
  await expect(notes).toHaveValue('refused twice');

  refusing = false;
  await pressAndAwaitSave(page, page.locator('[data-day-save-retry]'), `/api/v1/days/${today}`);
  await expect(dashboardSaveForm(page)).not.toHaveAttribute('data-autosave-dirty', 'true');
  await expect(page.locator('[data-day-save-failed]')).toHaveCount(0);
  await insights(page).click();
  await expect(page).toHaveURL(/\/stats/);
  expect(prompts(), 'a saved day leaves without a question').toBe(0);
});

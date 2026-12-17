import { parseISODateParts } from './support/iso-date-helpers';
import { expect, test, type Locator, type Page } from './support/fixtures';
import { saveDashboardEntry } from './support/dashboard-helpers';
import { clearDateField, fillDateField } from './support/date-field-helpers';
import { ensureNotesFieldVisible } from './support/note-helpers';
import { setRequestTimezoneFromBrowser } from './support/timezone-helpers';
import { openCalendarDayEditor, saveDayEditorForm } from './support/stats-helpers';
import { checkStyledControl } from './support/form-helpers';
import { openSettingsSection, revealSettingsSection } from './support/settings-section-helpers';
import {
  apiOriginHeader,
  completeOnboardingIfPresent,
  confirmRecoveryCode,
  continueFromRecoveryCode,
  createCredentials,
  expectDedicatedRecoveryPage,
  expectInlineRegisterRecoveryStep,
  loginViaUI,
  logoutViaAPI,
  readRecoveryCode,
  registerOwnerViaUI,
  requestSubmitForm,
} from './support/auth-helpers';

function toISODate(date: Date): string {
  const copy = new Date(date);
  copy.setHours(0, 0, 0, 0);
  const yyyy = copy.getFullYear();
  const mm = String(copy.getMonth() + 1).padStart(2, '0');
  const dd = String(copy.getDate()).padStart(2, '0');
  return `${yyyy}-${mm}-${dd}`;
}

function isoDaysAgo(days: number): string {
  return toISODate(new Date(Date.now() - days * 24 * 60 * 60 * 1000));
}

function shiftISODate(iso: string, days: number): string {
  const [y, m, d] = parseISODateParts(iso);
  const date = new Date(y, m - 1, d);
  date.setDate(date.getDate() + days);
  return toISODate(date);
}

async function setRangeValue(locator: Locator, value: number): Promise<void> {
  await locator.evaluate((element, rawValue) => {
    const input = element as HTMLInputElement;
    input.value = String(rawValue);
    input.dispatchEvent(new Event('input', { bubbles: true }));
    input.dispatchEvent(new Event('change', { bubbles: true }));
  }, value);
}

async function registerOwnerAndOpenSettings(page: Page, prefix: string, section = 'settings-cycle') {
  const creds = createCredentials(prefix);

  await registerOwnerViaUI(page, creds);
  await expectInlineRegisterRecoveryStep(page);

  const recoveryCode = await readRecoveryCode(page);
  await continueFromRecoveryCode(page);
  await completeOnboardingIfPresent(page);

  await openSettingsSection(page, section);
  await expect(page).toHaveURL(/\/settings(#[\w-]+)?$/);

  return { ...creds, recoveryCode };
}

async function todayISOFromCalendar(page: Page): Promise<string> {
  const todayButton = page.locator('button[data-day]:has(.calendar-today-pill)').first();
  await expect(todayButton).toBeVisible();
  const todayISO = await todayButton.getAttribute('data-day');
  expect(todayISO).toMatch(/^\d{4}-\d{2}-\d{2}$/);
  return todayISO!;
}

async function openCalendarNotes(form: Locator): Promise<void> {
  await ensureNotesFieldVisible(form, '#calendar-notes');
}

async function saveTodayEntry(page: Page, note: string): Promise<void> {
  await page.goto('/dashboard');
  await expect(page).toHaveURL(/\/dashboard$/);

  // The dashboard is autosave-only: the seeding edits go through the shared
  // helper, which waits on the autosave request they trigger.
  await saveDashboardEntry(page, async () => {
    await page.locator('input[name="is_period"]').check();
    await checkStyledControl(page.locator('input[name="flow"][value="medium"]'));
    await ensureNotesFieldVisible(page, '#today-notes');
    await page.locator('#today-notes').fill(note);
  });
}

async function createCustomSymptom(page: Page, name: string): Promise<void> {
  const section = page.locator('#settings-symptoms');
  const form = section.locator('[data-symptom-create-form]');

  await form.locator('#settings-new-symptom-name').fill(name);
  await form.locator('[data-icon-option]').first().click();
  await form.locator('button[type="submit"]').click();

  await expect(section.locator(`[data-custom-symptom-row][data-symptom-name="${name}"]`)).toBeVisible();
}

test.describe('Settings: password, export, clear data, delete account', () => {
  test('password-only settings forms include hidden username context for autocomplete', async ({
    page,
  }) => {
    const creds = await registerOwnerAndOpenSettings(page, 'settings-password-context');

    const forms = [
      page.locator('#settings-change-password-form'),
      page.locator('form[action="/api/v1/users/current/data-wipe"]'),
      page.locator('form[hx-delete="/api/v1/users/current"]'),
    ];

    for (const form of forms) {
      const usernameContext = form.locator('input[autocomplete="username"][name="username"]');
      await expect(usernameContext).toHaveCount(1);
      await expect(usernameContext).toHaveValue(creds.email);
    }
  });

  test('change password success rotates credentials: old password rejected, new password works', async ({
    page,
  }) => {
    const creds = await registerOwnerAndOpenSettings(page, 'settings-password-rotate', 'settings-account');
    const newPassword = 'NewStrongPass2';

    await page.locator('#settings-current-password').fill(creds.password);
    await page.locator('#settings-new-password').fill(newPassword);
    await page.locator('#settings-confirm-password').fill(newPassword);
    await requestSubmitForm(page.locator('form[action="/api/v1/users/current/password"]'));

    await expect(page).toHaveURL(/\/settings(#[\w-]+)?$/);
    await expect(page.locator('#settings-change-password-status .status-ok').first()).toBeVisible();
    // The success is answered in the card alone (no toast) and the typed
    // passwords do not outlive the change in the page.
    await expect(page.locator('#settings-current-password')).toHaveValue('');
    await expect(page.locator('#settings-new-password')).toHaveValue('');
    await expect(page.locator('#settings-confirm-password')).toHaveValue('');

    await logoutViaAPI(page);
    await loginViaUI(page, creds);
    await expect(page).toHaveURL(/\/login$/);
    await expect(page.locator('.status-error')).toBeVisible();

    await loginViaUI(page, { email: creds.email, password: newPassword });
    await expect(page).toHaveURL(/\/(dashboard|onboarding)(?:\?.*)?$/);
  });

  test('change password validation: wrong current, mismatch, weak password', async ({ page }) => {
    const creds = await registerOwnerAndOpenSettings(page, 'settings-password-validation', 'settings-account');
    let passwordRequests = 0;

    page.on('request', (request) => {
      if (
        request.method() === 'PUT' &&
        request.url().includes('/api/v1/users/current/password')
      ) {
        passwordRequests += 1;
      }
    });

    const changePasswordForm = page.locator('form[action="/api/v1/users/current/password"]');
    const checklist = page.locator('#settings-change-password-form [data-password-guidance]');

    await expect(checklist.locator('[data-password-rule-item="length"]')).toHaveAttribute(
      'data-met',
      'false'
    );

    await page.locator('#settings-current-password').fill('WrongPass1');
    await page.locator('#settings-new-password').fill('ValidStrong2');
    await page.locator('#settings-confirm-password').fill('ValidStrong2');
    await requestSubmitForm(changePasswordForm);
    await expect(page.locator('#settings-change-password-status .status-error')).toBeVisible();
    await expect.poll(() => passwordRequests).toBe(1);

    await expect(checklist.locator('[data-password-rule-item="upper"]')).toHaveAttribute(
      'data-met',
      'true'
    );
    await expect(checklist.locator('[data-password-rule-item="lower"]')).toHaveAttribute(
      'data-met',
      'true'
    );
    await expect(checklist.locator('[data-password-rule-item="digit"]')).toHaveAttribute(
      'data-met',
      'true'
    );

    await page.locator('#settings-current-password').fill(creds.password);
    await page.locator('#settings-new-password').fill('ValidStrong2');
    await page.locator('#settings-confirm-password').fill('DifferentStrong3');
    await requestSubmitForm(changePasswordForm);
    await expect(page.locator('#settings-change-password-status .status-error')).toBeVisible();
    await expect.poll(() => passwordRequests).toBe(1);
    await expect(page.locator('#settings-new-password')).toHaveValue('ValidStrong2');
    await expect(page.locator('#settings-confirm-password')).toHaveValue('DifferentStrong3');

    await page.locator('#settings-current-password').fill(creds.password);
    await page.locator('#settings-new-password').fill('weakpass');
    await page.locator('#settings-confirm-password').fill('weakpass');
    await requestSubmitForm(changePasswordForm);
    await expect(page.locator('#settings-change-password-status .status-error')).toBeVisible();
    await expect.poll(() => passwordRequests).toBe(1);
    await expect(checklist.locator('[data-password-rule-item="length"]')).toHaveAttribute(
      'data-met',
      'true'
    );
    await expect(checklist.locator('[data-password-rule-item="upper"]')).toHaveAttribute(
      'data-met',
      'false'
    );
    await expect(checklist.locator('[data-password-rule-item="digit"]')).toHaveAttribute(
      'data-met',
      'false'
    );
  });

  test('recovery code regeneration uses dedicated recovery page and returns to settings', async ({
    page,
  }) => {
    const state = await registerOwnerAndOpenSettings(page, 'settings-recovery-regenerate');
    const cycleForm = page.locator('#settings-cycle form[action="/api/v1/users/current/cycle"]');

    await expect(cycleForm).toBeVisible();
    await setRangeValue(page.locator('#settings-cycle-length'), 29);
    await setRangeValue(page.locator('#settings-period-length'), 6);
    await page.locator('input[name="unpredictable_cycle"]').uncheck();
    await cycleForm.locator('button[data-save-button]').click();
    await expect(page.locator('#settings-cycle-status .status-ok')).toBeVisible();

    await revealSettingsSection(page, 'settings-account');
    await revealSettingsSection(page, 'settings-account');
    await page
      .locator('form[action="/api/v1/users/current/recovery-code"] #settings-recovery-code-password')
      .fill(state.password);
    await page
      .locator('form[action="/api/v1/users/current/recovery-code"] button[type="submit"]')
      .click();
    await expect(page.locator('#confirm-modal')).toBeVisible();
    await page.locator('#confirm-modal-accept').click();

    await expectDedicatedRecoveryPage(page);
    await expect(page.locator('form[action="/settings"]')).toBeVisible();

    const regeneratedRecoveryCode = await readRecoveryCode(page);
    expect(regeneratedRecoveryCode).not.toBe(state.recoveryCode);

    await confirmRecoveryCode(page);

    await expect(page).toHaveURL(/\/settings(?:\?.*)?$/);
    await expect(page.locator('.recovery-code-box')).toHaveCount(0);
    await expect(page.locator('#settings-cycle-length')).toHaveValue('29');
    await expect(page.locator('#settings-period-length')).toHaveValue('6');
    await expect(page.locator('input[name="unpredictable_cycle"]')).not.toBeChecked();
  });

  test('export CSV and JSON from settings return attachment responses with expected structure', async ({
    page,
  }) => {
    await registerOwnerAndOpenSettings(page, 'settings-export');

    const exportNote = `export-note-${Date.now()}`;
    await saveTodayEntry(page, exportNote);

    await page.goto('/settings');
    await expect(page).toHaveURL(/\/settings(#[\w-]+)?$/);

    // GET-only route: CSRF gates state-changing methods, so no token is sent.
    // The explicit Origin keeps the call valid under the HTTPS posture, where
    // the CSRF middleware rejects mutating requests without one.
    const csvResponse = await page.request.get('/api/v1/exports/csv', {
      headers: apiOriginHeader(page),
    });

    expect(csvResponse.status()).toBe(200);
    expect(csvResponse.headers()['content-type'] || '').toContain('text/csv');
    expect(csvResponse.headers()['content-disposition'] || '').toContain('attachment;');
    expect(await csvResponse.text()).toContain(exportNote);

    const jsonResponse = await page.request.get('/api/v1/exports/json', {
      headers: apiOriginHeader(page),
    });

    expect(jsonResponse.status()).toBe(200);
    expect(jsonResponse.headers()['content-type'] || '').toContain('application/json');
    expect(jsonResponse.headers()['content-disposition'] || '').toContain('attachment;');

    const payload = (await jsonResponse.json()) as {
      exported_at?: unknown;
      entries?: Array<{ notes?: string }>;
    };

    expect(typeof payload.exported_at).toBe('string');
    expect(Array.isArray(payload.entries)).toBe(true);
    expect(payload.entries?.some((entry) => String(entry.notes || '') === exportNote)).toBe(true);
  });

  test('export date range defaults to browser today even when future entries exist', async ({ page }) => {
    await registerOwnerAndOpenSettings(page, 'settings-export-defaults');
    await setRequestTimezoneFromBrowser(page);

    await page.goto('/calendar');
    const todayISO = await todayISOFromCalendar(page);
    const futureISO = shiftISODate(todayISO, 4);

    // A note, not a period: a period is an observation and is refused past
    // today+2, while a future entry of any other kind is still stored.
    const dayEditorForm = await openCalendarDayEditor(page, futureISO);
    await openCalendarNotes(dayEditorForm);
    await dayEditorForm.locator('#calendar-notes').fill(`future-export-${Date.now()}`);
    await saveDayEditorForm(page, futureISO, dayEditorForm);

    await openSettingsSection(page, 'settings-data');
    await expect(page).toHaveURL(/\/settings(#[\w-]+)?$/);
    await expect(page.locator('#export-to')).toHaveValue(todayISO);
    await expect(page.locator('#export-to')).toHaveAttribute('max', futureISO);
  });

  test('export range fields stay stable while editing instead of snapping back to bounds', async ({
    page,
  }) => {
    await registerOwnerAndOpenSettings(page, 'settings-export-stable-range');

    await openSettingsSection(page, 'settings-data');
    await expect(page).toHaveURL(/\/settings(#[\w-]+)?$/);

    const exportTo = page.locator('#export-to');
    const exportButtons = page.locator('button[data-export-action]');
    const initialValue = String(await exportTo.inputValue());

    await clearDateField(exportTo);
    await expect(exportTo).toHaveValue('');
    await expect(exportButtons.first()).toBeDisabled();

    await fillDateField(exportTo, initialValue);
    await expect(exportTo).toHaveValue(initialValue);
    await expect(exportButtons.first()).toBeEnabled();
  });

  test('export invalid date range is blocked before download', async ({ page }) => {
    await registerOwnerAndOpenSettings(page, 'settings-export-invalid-range');

    await openSettingsSection(page, 'settings-data');
    await expect(page).toHaveURL(/\/settings(#[\w-]+)?$/);

    const exportFrom = page.locator('#export-from');
    const exportTo = page.locator('#export-to');
    const exportButton = page.locator('button[data-export-action]').first();
    const maxValue = String(await exportTo.inputValue());
    const laterFrom = shiftISODate(maxValue, -1);
    const earlierTo = shiftISODate(maxValue, -3);

    await expect(exportButton).toBeEnabled();
    await fillDateField(exportFrom, laterFrom);
    await fillDateField(exportTo, earlierTo);
    await expect(exportTo).toHaveValue(earlierTo);
    await expect(exportButton).toBeDisabled();
  });

  test('export presets stay ordered and anchor to browser today even with future entries', async ({
    page,
  }) => {
    await registerOwnerAndOpenSettings(page, 'settings-export-presets-ordered');
    await setRequestTimezoneFromBrowser(page);

    await page.goto('/calendar');
    const todayISO = await todayISOFromCalendar(page);
    const futureISO = shiftISODate(todayISO, 4);

    // A note, not a period: see the test above.
    const dayEditorForm = await openCalendarDayEditor(page, futureISO);
    await openCalendarNotes(dayEditorForm);
    await dayEditorForm.locator('#calendar-notes').fill(`future-preset-${Date.now()}`);
    await saveDayEditorForm(page, futureISO, dayEditorForm);

    await openSettingsSection(page, 'settings-data');
    await expect(page).toHaveURL(/\/settings(#[\w-]+)?$/);

    await page.locator('button[data-export-preset="365"]').click();

    const exportFrom = page.locator('#export-from');
    const exportTo = page.locator('#export-to');
    const fromValue = await exportFrom.inputValue();
    const toValue = await exportTo.inputValue();

    expect(fromValue <= toValue).toBeTruthy();
    expect(toValue).toBe(todayISO);
  });

  test('clear data removes tracked entry and resets cycle defaults', async ({ page }) => {
    const creds = await registerOwnerAndOpenSettings(page, 'settings-clear-data');

    // Addressed by id, not by tag+class: these cards are disclosures now, and a
    // selector naming the tag stops matching the day the tag changes.
    const dangerZone = page.locator('#settings-danger-zone');
    await expect(dangerZone.locator('form[action="/api/v1/users/current/data-wipe"]')).toHaveCount(1);
    await expect(page.locator('#settings-data form[action="/api/v1/users/current/data-wipe"]')).toHaveCount(0);

    await setRangeValue(page.locator('#settings-cycle-length'), 35);
    await setRangeValue(page.locator('#settings-period-length'), 7);
    await fillDateField(page.locator('#settings-last-period-start'), isoDaysAgo(12));
    // Auto-period-fill is off by default for a new account, and clear-data
    // resets it to that same default. So the state that makes the reset
    // observable is ON before the wipe — the mirror of the
    // show_historical_phases note below, and of what this line asserted while
    // the default was the other way round.
    const autoPeriodFill = page.locator('#settings-cycle input[name="auto_period_fill"]');
    await autoPeriodFill.check();
    await expect(autoPeriodFill).toBeChecked();
    await page
      .locator('#settings-cycle form[action="/api/v1/users/current/cycle"] button[data-save-button]')
      .click();
    await expect(page.locator('#settings-cycle-status .status-ok')).toBeVisible();

    // Enable show_historical_phases so clear-data's reset of it below is a
    // real before/after check, not a no-op on an already-false default (the
    // #229 regression: it was missing from the clear-data reset map).
    const trackingSection = await revealSettingsSection(page, 'settings-tracking');
    await expect(trackingSection).toBeVisible();
    const showHistoricalPhasesToggle = trackingSection.locator('[data-tracking-setting="show-historical-phases"]');
    await trackingSection.locator('input[name="show_historical_phases"]').check();
    await expect(showHistoricalPhasesToggle).toHaveAttribute('data-active', 'true');
    await trackingSection.locator('button[data-save-button]').click();
    await expect(page.locator('#settings-tracking-status .status-ok')).toBeVisible();

    const clearNote = `clear-note-${Date.now()}`;
    await saveTodayEntry(page, clearNote);

    await openSettingsSection(page, 'settings-symptoms');
    await expect(page).toHaveURL(/\/settings(#[\w-]+)?$/);
    await createCustomSymptom(page, 'Reset me');
    // State before the wipe, asserted structurally: one active custom symptom
    // and no empty-state panel. The four `not.toContainText(...)` phrase checks
    // this replaces named copy that no longer exists anywhere in the app, so
    // they held no matter what the section rendered — including nothing.
    const symptomSection = page.locator('#settings-symptoms');
    await expect(symptomSection.locator('[data-custom-symptom-row]')).toHaveCount(1);
    await expect(symptomSection.locator('[data-symptom-group="active"]')).toBeVisible();
    await expect(symptomSection.locator('[data-symptom-empty-state]')).toHaveCount(0);

    await revealSettingsSection(page, 'settings-danger-zone');
    await revealSettingsSection(page, 'settings-danger-zone');
    await dangerZone.locator('#settings-clear-data-password').fill('WrongPass1');
    await dangerZone.locator('form[action="/api/v1/users/current/data-wipe"] button[type="submit"]').click();
    await expect(page.locator('#confirm-modal')).toBeHidden();
    await expect(page.locator('#settings-clear-data-status .status-error')).toBeVisible();

    await dangerZone.locator('#settings-clear-data-password').fill(creds.password);
    await dangerZone.locator('form[action="/api/v1/users/current/data-wipe"] button[type="submit"]').click();
    await expect(page.locator('#confirm-modal')).toBeVisible();
    await page.locator('#confirm-modal-accept').click();

    await expect(page).toHaveURL(/\/settings(#[\w-]+)?$/);

    await page.reload();
    await expect(page).toHaveURL(/\/settings(#[\w-]+)?$/);

    await expect(page.locator('#settings-cycle-length')).toHaveValue('28');
    await expect(page.locator('#settings-period-length')).toHaveValue('5');
    await expect(page.locator('#settings-cycle input[name="auto_period_fill"]')).not.toBeChecked();
    await expect(page.locator('#settings-last-period-start')).toHaveValue('');

    await revealSettingsSection(page, 'settings-tracking');
    await revealSettingsSection(page, 'settings-tracking');
    // #229 regression: show_historical_phases was loaded by LoadSettingsByID
    // but missing from the clear-data reset map, so it stayed stuck on
    // instead of visibly returning to its default (false/off) like every
    // sibling preference.
    await expect(page.locator('#settings-tracking input[name="show_historical_phases"]')).not.toBeChecked();
    await expect(showHistoricalPhasesToggle).toHaveAttribute('data-active', 'false');

    await page.goto('/dashboard');
    await expect(page).toHaveURL(/\/dashboard$/);
    await expect(page.locator('#today-notes')).toHaveValue('');
    await expect(page.locator('input[name="symptom_ids"]:checked')).toHaveCount(0);

    await openSettingsSection(page, 'settings-data');
    await expect(page.locator('[data-export-summary-total]')).toContainText('0');
    // After the wipe the section is back to its empty state: no rows, no
    // groups, and the "empty" panel rather than the "no active ones left" one.
    await revealSettingsSection(page, 'settings-symptoms');
    await revealSettingsSection(page, 'settings-symptoms');
    await expect(page.locator('#settings-symptoms [data-custom-symptom-row]')).toHaveCount(0);
    await expect(page.locator('#settings-symptoms [data-symptom-group]')).toHaveCount(0);
    await expect(
      page.locator('#settings-symptoms [data-symptom-empty-state="empty"]')
    ).toBeVisible();
  });

  test('delete account requires valid password and removes account on success', async ({ page }) => {
    const creds = await registerOwnerAndOpenSettings(page, 'settings-delete-account', 'settings-danger-zone');

    const deleteForm = page.locator('form[hx-delete="/api/v1/users/current"]');

    // A wrong password is refused before the irreversible confirm opens.
    await deleteForm.locator('#settings-delete-password').fill('WrongPass1');
    await deleteForm.locator('button[type="submit"]').click();
    await expect(page.locator('#delete-account-feedback .status-error')).toBeVisible();
    await expect(page.locator('#confirm-modal')).toBeHidden();
    await expect(page).toHaveURL(/\/settings(#[\w-]+)?$/);

    await deleteForm.locator('#settings-delete-password').fill(creds.password);
    await deleteForm.locator('button[type="submit"]').click();
    await expect(page.locator('#confirm-modal')).toBeVisible();
    await page.locator('#confirm-modal-accept').click();

    await expect(page).toHaveURL(/\/login$/);

    await loginViaUI(page, creds);
    await expect(page).toHaveURL(/\/login$/);
    await expect(page.locator('.status-error')).toBeVisible();
  });
});

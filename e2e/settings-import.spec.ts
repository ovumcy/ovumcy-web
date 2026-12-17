import { expect, test, type Page } from './support/fixtures';
import {
  apiOriginHeader,
  completeOnboardingIfPresent,
  continueFromRecoveryCode,
  createCredentials,
  expectInlineRegisterRecoveryStep,
  readRecoveryCode,
  registerOwnerViaUI,
} from './support/auth-helpers';
import { openSettingsSection } from './support/settings-section-helpers';

const IMPORT_SECTION = '[data-import-section]';

type ExportEntry = { date?: string; flow?: string };
type ExportPayload = { entries?: ExportEntry[] };

async function registerOwnerAndOpenSettings(page: Page, prefix: string) {
  const creds = createCredentials(prefix);

  await registerOwnerViaUI(page, creds);
  await expectInlineRegisterRecoveryStep(page);
  await readRecoveryCode(page);
  await continueFromRecoveryCode(page);
  await completeOnboardingIfPresent(page);

  await openSettingsSection(page, 'settings-import');
  await expect(page).toHaveURL(/\/settings(#[\w-]+)?$/);
  return creds;
}

function exportFileBuffer(entries: unknown): Buffer {
  return Buffer.from(JSON.stringify({ exported_at: new Date().toISOString(), entries }));
}

async function chooseImportFile(
  page: Page,
  name: string,
  buffer: Buffer,
  mimeType = 'application/json',
): Promise<void> {
  await page
    .locator(`${IMPORT_SECTION} [data-import-file]`)
    .setInputFiles({ name, mimeType, buffer });
}

async function submitImport(page: Page): Promise<void> {
  await page.locator(`${IMPORT_SECTION} [data-import-submit]`).click();
}

function lastToast(page: Page) {
  return page.locator('.toast-stack .toast-message').last();
}

async function exportedEntries(page: Page): Promise<ExportEntry[]> {
  const response = await page.request.get('/api/v1/exports/json', {
    headers: apiOriginHeader(page),
  });
  expect(response.ok()).toBeTruthy();
  const payload = (await response.json()) as ExportPayload;
  return payload.entries ?? [];
}

async function exportedDates(page: Page): Promise<string[]> {
  return (await exportedEntries(page)).map((entry) => String(entry.date ?? ''));
}

test.describe('Settings: restore from JSON backup', () => {
  test('owner restores a valid export and the imported day is created', async ({ page }) => {
    await registerOwnerAndOpenSettings(page, 'settings-import-happy');

    const file = exportFileBuffer([
      { date: '2026-08-01', period: true, flow: 'medium', cycle_factors: [] },
      { date: '2026-08-02', period: false, cycle_factors: [] },
    ]);
    await chooseImportFile(page, 'ovumcy-export.json', file);
    await submitImport(page);

    await expect(lastToast(page)).toBeVisible();

    // End-to-end effect (locale-independent): the imported day now round-trips
    // back out through the export the restore is the inverse of.
    expect(await exportedDates(page)).toContain('2026-08-01');
  });

  test('malformed file surfaces a toast without crashing the page', async ({ page }) => {
    await registerOwnerAndOpenSettings(page, 'settings-import-malformed');

    await chooseImportFile(page, 'broken.json', Buffer.from('{not valid json'));
    await submitImport(page);

    await expect(lastToast(page)).toBeVisible();
    // The page stays interactive (no navigation / crash on the 400).
    await expect(page.locator(IMPORT_SECTION)).toBeVisible();
  });

  test('submitting with no file selected shows a prompt and imports nothing', async ({ page }) => {
    await registerOwnerAndOpenSettings(page, 'settings-import-empty');

    // Positive anchor: prove the probe can move at all before asking it to stay
    // still. A restore path that imports nothing, or an export that never lists
    // the day, satisfies "unchanged" for entirely the wrong reason.
    await chooseImportFile(
      page,
      'ovumcy-export.json',
      exportFileBuffer([{ date: '2026-10-01', period: true, flow: 'light', cycle_factors: [] }]),
    );
    await submitImport(page);
    await expect(lastToast(page)).toBeVisible();
    const before = await exportedDates(page);
    expect(before).toContain('2026-10-01');

    // Reload so the file input is empty again — the precondition this test is
    // named for — and so the toast asserted below can only be the one the
    // no-file submit produced.
    await page.reload();
    await expect(page).toHaveURL(/\/settings(#[\w-]+)?$/);
    await expect(page.locator(`${IMPORT_SECTION} [data-import-file]`)).toHaveJSProperty('value', '');
    await expect(page.locator('.toast-stack .toast-message')).toHaveCount(0);

    await submitImport(page);

    await expect(lastToast(page)).toBeVisible();
    expect(await exportedDates(page)).toEqual(before);
  });

  test('re-importing the same export skips existing days (no duplicate, no overwrite)', async ({
    page,
  }) => {
    await registerOwnerAndOpenSettings(page, 'settings-import-skip');
    const file = exportFileBuffer([
      { date: '2026-09-01', period: true, flow: 'light', cycle_factors: [] },
    ]);

    await chooseImportFile(page, 'export.json', file);
    await submitImport(page);
    await expect(lastToast(page)).toBeVisible();
    expect(await exportedDates(page)).toContain('2026-09-01');

    // The repeat carries a DIFFERENT value for the same day, so "no overwrite"
    // is observable, and the test waits for the repeat's own import response:
    // the toast from the first import is still on screen, so a toast wait would
    // be satisfied before the second submit had even been sent.
    const repeatFile = exportFileBuffer([
      { date: '2026-09-01', period: true, flow: 'heavy', cycle_factors: [] },
    ]);
    await chooseImportFile(page, 'export.json', repeatFile);
    const [repeatResponse] = await Promise.all([
      page.waitForResponse(
        (response) =>
          response.request().method() === 'POST' &&
          new URL(response.url()).pathname === '/api/v1/imports/json',
      ),
      submitImport(page),
    ]);
    expect(repeatResponse.status()).toBeLessThan(500);

    // Skip-existing: the day is present exactly once, never duplicated, and it
    // still holds the value the first import wrote.
    const entries = (await exportedEntries(page)).filter((entry) => entry.date === '2026-09-01');
    expect(entries).toHaveLength(1);
    expect(entries[0]?.flow).toBe('light');
  });
});

import { test, expect, type Page } from './support/fixtures';
import { apiOriginHeader } from './support/auth-helpers';
import { isoToday, markCycleStartViaAPI, registerAndOnboardWithStartDaysAgo, shiftISODate } from './support/stats-helpers';

/**
 * WEB-599: logged sex days by cycle day over completed cycles. The panel reads
 * only what the owner logged — no fertile-window or ovulation overlay — and
 * shows an empty state until there is enough of it.
 */
async function apiHeaders(page: Page): Promise<Record<string, string>> {
  await page.goto('/dashboard');
  const csrf = (await page.locator('meta[name="csrf-token"]').getAttribute('content')) ?? '';
  return { ...apiOriginHeader(page), 'X-CSRF-Token': csrf, 'Content-Type': 'application/json' };
}

/** Starts 60, 42, 24 and 6 days ago: three completed 18-day cycles. */
async function seedThreeCompletedCycles(page: Page, prefix: string): Promise<string> {
  await registerAndOnboardWithStartDaysAgo(page, prefix, 60);
  const today = isoToday();
  for (const daysAgo of [42, 24, 6]) {
    await markCycleStartViaAPI(page, shiftISODate(today, -daysAgo));
  }
  return today;
}

async function saveSex(page: Page, isoDate: string, sexActivity: 'protected' | 'unprotected'): Promise<void> {
  const response = await page.request.put(`/api/v1/days/${isoDate}`, {
    headers: await apiHeaders(page),
    data: { sex_activity: sexActivity },
  });
  expect(response.status(), `save sex activity on ${isoDate}`).toBeLessThan(400);
}

test.describe('Stats: logged sex by cycle day', () => {
  test('counts logged days by cycle day and type, leaving out the running cycle', async ({ page }) => {
    const today = await seedThreeCompletedCycles(page, 'stats-sex-activity');
    // Day 7 and day 10 of the first cycle (after its period), day 9 of the third; the running cycle's day 3 is not counted.
    await saveSex(page, shiftISODate(today, -54), 'protected');
    await saveSex(page, shiftISODate(today, -51), 'unprotected');
    await saveSex(page, shiftISODate(today, -16), 'unprotected');
    await saveSex(page, shiftISODate(today, -4), 'protected');

    await page.goto('/stats');
    const panel = page.locator('[data-stats-sex-activity]');
    await expect(panel).toBeVisible();
    await expect(panel.locator('[data-stats-sex-activity-empty]')).toHaveCount(0);
    await expect(panel.locator('[data-stats-sex-activity-summary]')).toContainText('3 logged days');

    const buckets = panel.locator('[data-sex-activity-bucket]');
    // 18-day cycles: no bucket past day 21.
    await expect(buckets).toHaveCount(3);
    const first = panel.locator('[data-sex-activity-bucket][data-day-start="1"][data-day-end="7"]');
    await expect(first).toHaveAttribute('data-protected', '1');
    await expect(first).toHaveAttribute('data-unprotected', '0');
    const second = panel.locator('[data-sex-activity-bucket][data-day-start="8"][data-day-end="14"]');
    await expect(second).toHaveAttribute('data-protected', '0');
    await expect(second).toHaveAttribute('data-unprotected', '2');
    await expect(panel.getByRole('progressbar')).toHaveCount(3);
    await expect(panel).not.toContainText(/fertile|ovulation/i);
  });

  test('shows the empty state below the data floor and disappears when the section is hidden', async ({ page }) => {
    const today = await seedThreeCompletedCycles(page, 'stats-sex-activity-empty');
    await saveSex(page, shiftISODate(today, -54), 'protected');

    await page.goto('/stats');
    const panel = page.locator('[data-stats-sex-activity]');
    await expect(panel.locator('[data-stats-sex-activity-empty]')).toBeVisible();
    await expect(panel.locator('[data-sex-activity-bucket]')).toHaveCount(0);

    const hidden = await page.request.patch('/api/v1/users/current/tracking', {
      headers: await apiHeaders(page),
      data: {
        track_bbt: false,
        temperature_unit: 'c',
        track_cervical_mucus: false,
        hide_sex_chip: true,
        hide_cycle_factors: false,
        hide_notes_field: false,
        show_historical_phases: false,
      },
    });
    expect(hidden.status(), 'hide the sex section').toBeLessThan(400);
    await page.goto('/stats');
    await expect(page.locator('[data-stats-sex-activity]')).toHaveCount(0);
  });
});

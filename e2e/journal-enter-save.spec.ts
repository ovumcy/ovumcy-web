import { expect, test, type Page } from './support/fixtures';
import { apiOriginHeader } from './support/auth-helpers';
import { registerAndOnboardWithStartDaysAgo, todayISOFromDashboard } from './support/stats-helpers';

/**
 * Enter in a journal field sends the day through the journal's own save. While
 * that save is not accepted, the page does not reload over the typed value:
 * not on the new day, not by a cycle-start mark, not by a goal switch.
 */

async function showTemperature(page: Page): Promise<void> {
  const csrf = (await page.locator('meta[name="csrf-token"]').getAttribute('content')) ?? '';
  const response = await page.request.fetch('/api/v1/users/current/tracking', {
    method: 'PATCH',
    headers: { ...apiOriginHeader(page), 'X-CSRF-Token': csrf, 'Content-Type': 'application/json' },
    data: { track_bbt: true, temperature_unit: 'c' },
  });
  expect(response.status()).toBeLessThan(400);
}

const WAYS: Record<string, (page: Page) => Promise<void>> = {
  'the new day': async (page) => {
    await page.clock.setFixedTime(Date.now() + 24 * 60 * 60 * 1000);
    await page.evaluate(() => document.dispatchEvent(new Event('visibilitychange')));
  },
  'a cycle-start mark': async (page) => {
    await page.locator('[data-dashboard-cycle-start-button]').click();
    const question = page.locator('#confirm-modal-accept');
    await question.click({ timeout: 2_000 }).catch(() => undefined);
  },
  'a goal switch': async (page) => {
    await page.locator('[data-usage-goal-chip]').click();
    await page.locator('[data-usage-goal-choice]').first().click();
  },
};

for (const [way, reloadBy] of Object.entries(WAYS)) {
  test(`a value refused after Enter outlives ${way}`, async ({ browserErrors, page }) => {
    test.slow();
    browserErrors.allow(
      /^console\.error: Failed to load resource: the server responded with a status of 503/,
      'this test refuses the saves, and the browser logging that answer is the behaviour under test'
    );
    await registerAndOnboardWithStartDaysAgo(page, 'journal-enter', 40);
    const today = await todayISOFromDashboard(page);
    await showTemperature(page);
    await page.goto('/dashboard');
    let refusing = true;
    await page.route(`**/api/v1/days/${today}`, async (route) => {
      if (route.request().method() === 'PATCH' && refusing) {
        await route.fulfill({ status: 503, body: '' });
        return;
      }
      await route.fallback();
    });
    await page.evaluate(() => {
      document.documentElement.dataset.sameDocument = 'true';
      document.querySelectorAll<HTMLDetailsElement>('[data-dashboard-save-form] details').forEach((details) => {
        details.open = true;
      });
    });

    const temperature = page.locator('[data-dashboard-save-form] [name="bbt"]');
    await temperature.fill('36.61');
    const first = page.waitForResponse((response) => response.request().method() === 'PATCH');
    await temperature.press('Enter');
    expect((await first).status()).toBe(503);
    await expect(page.locator('[data-day-save-failed]')).toBeVisible();

    await reloadBy(page);
    // A reload would be under way by now; a page that stays has nothing to wait for.
    await page.waitForTimeout(1_000);
    await expect(page.locator('html')).toHaveAttribute('data-same-document', 'true');
    await expect(temperature).toHaveValue('36.61');

    refusing = false;
    const saved = page.waitForResponse((response) => response.request().method() === 'PATCH' && response.ok());
    await page.locator('[data-day-save-retry]').click();
    await saved;
    const stored = await page.request.get(`/api/v1/days/${today}`, { headers: { Accept: 'application/json' } });
    expect(((await stored.json()) as { bbt: number }).bbt).toBe(36.61);
  });
}

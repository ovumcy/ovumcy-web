import { expect, test, type Page } from './support/fixtures';
import { saveSettingsLanguage } from './support/language-helpers';
import { localeText, SUPPORTED_LOCALES } from './support/locale-helpers';
import { assertNoHorizontalOverflow } from './support/mobile-layout-helpers';
import {
  markCycleStartViaAPI,
  registerAndOnboardWithStartDaysAgo,
  shiftISODate,
} from './support/stats-helpers';

/**
 * Dashboard on the narrowest supported phones (WEB-259): the status line keeps
 * "Label:" together and never strands a separator, the goal-chip panel stays in
 * the viewport, the capped ribbon says it is capped, and the ribbon cells name
 * today and the fertile window.
 */
const WIDTHS = [375, 320];

async function lineCount(page: Page, selector: string): Promise<number> {
  return page.evaluate((sel) => {
    const item = document.querySelector<HTMLElement>(sel)?.parentElement;
    // The label's text: a bare text node of the item, or of its label span
    // (whose icon would add a line box of its own).
    const holder = item?.querySelector(':scope > .dashboard-status-label') ?? item;
    const label = Array.from(holder?.childNodes ?? []).find(
      (node) => node.nodeType === Node.TEXT_NODE && (node.textContent ?? '').trim() !== '',
    );
    if (!label) {
      return -1;
    }
    const range = document.createRange();
    range.selectNodeContents(label);
    return new Set(Array.from(range.getClientRects()).map((rect) => Math.round(rect.top))).size;
  }, selector);
}

test.describe('Dashboard on small screens', () => {
  test('status labels stay whole, the goal chip fits, ribbon cells name today and fertile', async ({
    page,
  }) => {
    const anchor = await registerAndOnboardWithStartDaysAgo(page, 'dash-small', 10);
    for (const offset of [-84, -56, -28]) {
      await markCycleStartViaAPI(page, shiftISODate(anchor, offset));
    }

    for (const width of WIDTHS) {
      await page.setViewportSize({ width, height: 700 });
      await page.goto('/dashboard');
      await page.locator('[data-usage-goal-chip]').click();
      await expect(page.locator('[data-usage-goal-quick-switch]')).toBeVisible();
      await assertNoHorizontalOverflow(page);

      const panel = await page.locator('[data-usage-goal-quick-switch]').boundingBox();
      expect(panel!.x + panel!.width, `goal panel leaves the viewport at ${width}px`).toBeLessThanOrEqual(
        width + 1,
      );

      expect(await lineCount(page, '[data-dashboard-next-period]'), `next-period label wraps at ${width}px`).toBe(
        1,
      );

      const separators = await page.evaluate(() =>
        Array.from(document.querySelectorAll<HTMLElement>('.dashboard-status-separator')).filter(
          (node) => node.offsetParent !== null,
        ).length,
      );
      expect(separators, `status separators stay visible at ${width}px`).toBe(0);
    }

    // The cells are hidden from assistive tech; the summary names today's day
    // and the fertile window once, instead of one named image per day.
    await expect(page.locator('[data-cycle-ribbon-cells]')).toHaveAttribute('aria-hidden', 'true');
    await expect(page.locator('[data-cycle-ribbon-day][aria-label], [data-cycle-ribbon-day][role]')).toHaveCount(0);
    await expect(page.locator('[data-cycle-ribbon-day][data-today="true"]')).toHaveCount(1);
    await expect(page.locator('[data-cycle-ribbon-today-marker]')).toHaveText(localeText('en', 'nav.today'));
    await expect(page.locator('[data-cycle-ribbon-day][data-fertile="true"]').first()).toBeAttached();
    await expect(page.locator('[data-cycle-ribbon-summary]')).toContainText(localeText('en', 'calendar.legend.fertility'));
  });

  test('the ribbon labels today, its ends and its key in every locale, inside the card', async ({
    page,
  }) => {
    // Uneven completed cycles (31, 29, 29 days) give the next period a start
    // window, so every key entry the owner can meet is on the ribbon.
    const anchor = await registerAndOnboardWithStartDaysAgo(page, 'dash-ribbon-key', 10);
    for (const offset of [-89, -58, -29]) {
      await markCycleStartViaAPI(page, shiftISODate(anchor, offset));
    }

    for (const locale of SUPPORTED_LOCALES) {
      // The interface form is folded on a phone; switch at desktop width.
      await page.setViewportSize({ width: 1280, height: 900 });
      await page.goto('/settings');
      await saveSettingsLanguage(page, locale);
      await page.setViewportSize({ width: 320, height: 700 });
      await page.goto('/dashboard');

      const ribbon = page.locator('[data-dashboard-cycle-ribbon]');
      const todayDay = await ribbon.locator('[data-cycle-ribbon-day][data-today="true"]').getAttribute('data-cycle-ribbon-day');
      const lastDay = await ribbon.locator('[data-cycle-ribbon-day]').last().getAttribute('data-cycle-ribbon-day');
      expect(todayDay, 'fixture: today is cycle day 11').toBe('11');

      await expect(ribbon.locator('[data-cycle-ribbon-today-marker]')).toHaveText(localeText(locale, 'nav.today'));
      const scale = ribbon.locator('[data-cycle-ribbon-scale] > *');
      await expect(scale.first()).toHaveText('1');
      await expect(scale.last()).toHaveText(lastDay ?? '');
      await expect(ribbon.locator('[data-cycle-ribbon-scale] > [data-today="true"]')).toHaveText(todayDay ?? '');

      const legend = ribbon.locator('[data-cycle-ribbon-legend]');
      // The key's own wording: the name, the ≈ sign and (read aloud) the estimate word.
      for (const [item, nameKey] of [
        ['fertile', 'dashboard.cycle_legend_fertile'],
        ['start-window', 'dashboard.cycle_legend_start_window']
      ] as const) {
        const entry = legend.locator(`[data-cycle-ribbon-legend-item="${item}"]`);
        await expect(entry).toContainText(localeText(locale, nameKey));
        await expect(entry).toContainText('≈');
        await expect(entry).toContainText(localeText(locale, 'dashboard.cycle_legend_estimate'));
      }
      await expect(legend.locator('[data-cycle-ribbon-legend-item="phase-menstrual"]')).toHaveText(localeText(locale, 'phases.menstrual'));

      const summary = ribbon.locator('[data-cycle-ribbon-summary]');
      await expect(summary).toContainText(localeText(locale, 'calendar.legend.fertility'));
      await expect(summary).toContainText(localeText(locale, 'calendar.legend.start_window'));

      const card = await page.locator('[data-dashboard-status-header]').boundingBox();
      for (const label of [ribbon.locator('[data-cycle-ribbon-today-marker]'), scale.first(), scale.last(), legend]) {
        const box = await label.boundingBox();
        expect(box && card && box.x >= card.x && box.x + box.width <= card.x + card.width, `${locale}: a ribbon label stays inside the card`).toBe(true);
      }
      await assertNoHorizontalOverflow(page);
    }
  });

  test('with no stored choice a phone shows both views; a stored choice hides one', async ({ page }) => {
    const anchor = await registerAndOnboardWithStartDaysAgo(page, 'dash-cycle-views', 10);
    for (const offset of [-89, -58, -29]) {
      await markCycleStartViaAPI(page, shiftISODate(anchor, offset));
    }
    const ring = page.locator('[data-dashboard-cycle-ring] svg');
    const ribbonView = page.locator('[data-cycle-ribbon-view]');
    const legend = page.locator('[data-cycle-ribbon-legend]');

    await page.setViewportSize({ width: 375, height: 700 });
    await page.goto('/dashboard');
    await expect(ring).toBeVisible();
    await expect(page.locator('[data-cycle-ring-today]')).toHaveCount(1);
    await expect(ribbonView).toBeVisible();
    await expect(legend.locator('[data-legend-scope="ribbon"]').first()).toBeVisible();
    await assertNoHorizontalOverflow(page);

    await page.evaluate(() => window.localStorage.setItem('ovumcy_cycle_ribbon', 'off'));
    await page.goto('/dashboard');
    await expect(ring).toBeVisible();
    await expect(ribbonView).toBeHidden();
    // The ring alone carries no key: its phase is named in words beside it.
    await expect(legend).toBeHidden();
    await expect(page.locator('[data-cycle-ribbon-summary]')).toHaveCount(1);

    await page.evaluate(() => {
      window.localStorage.setItem('ovumcy_cycle_ribbon', 'on');
      window.localStorage.setItem('ovumcy_cycle_ring', 'off');
    });
    await page.goto('/dashboard');
    await expect(ring).toBeHidden();
    await expect(ribbonView).toBeVisible();
  });

  test('at 390x844 with both views shown the diary heading and its day switch sit above the fold (WEB-644)', async ({
    page,
  }) => {
    const anchor = await registerAndOnboardWithStartDaysAgo(page, 'dash-fold', 10);
    for (const offset of [-89, -58, -29]) {
      await markCycleStartViaAPI(page, shiftISODate(anchor, offset));
    }
    await page.setViewportSize({ width: 390, height: 844 });
    await page.goto('/dashboard');
    // Both views at once is the default the check is about.
    await expect(page.locator('[data-dashboard-cycle-ring] svg')).toBeVisible();
    await expect(page.locator('[data-cycle-ribbon-view]')).toBeVisible();

    const heading = page.locator('.dashboard-journal-card .journal-subtitle');
    const box = await heading.boundingBox();
    expect(box, 'the diary heading is rendered').not.toBeNull();
    // The tab bar covers the foot of the viewport: the quick action must clear it.
    const tabbar = await page.locator('nav.mobile-tabbar').boundingBox();
    const fold = tabbar ? tabbar.y : 844;
    expect(box!.y + box!.height, `diary heading bottom vs the fold at ${fold}px`).toBeLessThan(fold);
    const entrySwitch = await page.locator('.dashboard-entry-switch').boundingBox();
    expect(entrySwitch!.y + entrySwitch!.height, 'the Yesterday/Today switch is reachable without scrolling').toBeLessThan(fold);
  });

  test('a cycle past the 60-day ribbon says it is cut off', async ({ page }) => {
    const anchor = await registerAndOnboardWithStartDaysAgo(page, 'dash-ribbon-cap', 60);
    for (const offset of [-140, -70]) {
      await markCycleStartViaAPI(page, shiftISODate(anchor, offset));
    }
    await page.setViewportSize({ width: 375, height: 700 });
    await page.goto('/dashboard');

    const note = page.locator('[data-dashboard-cycle-ribbon-truncated]');
    await expect(note).toBeVisible();
    await expect(note).toContainText('60');
  });

  test('Escape closes the goal chip and returns focus to it', async ({ page }) => {
    await registerAndOnboardWithStartDaysAgo(page, 'dash-chip-escape', 10);
    await page.setViewportSize({ width: 375, height: 700 });
    await page.goto('/dashboard');

    const chip = page.locator('[data-usage-goal-chip]');
    await chip.click();
    const panel = page.locator('[data-usage-goal-quick-switch]');
    await expect(panel).toBeVisible();

    await page.keyboard.press('Escape');
    await expect(panel).toBeHidden();
    await expect(chip).toBeFocused();

    await chip.click();
    await expect(panel).toBeVisible();
    await page.locator('[data-usage-goal-choice]').first().focus();
    await page.keyboard.press('Escape');
    await expect(panel).toBeHidden();
    await expect(chip).toBeFocused();
  });

  test('ticking the period day refreshes the status header', async ({ page }) => {
    await registerAndOnboardWithStartDaysAgo(page, 'dash-hero-refresh', 10);
    await page.goto('/dashboard');

    const toggle = page.locator('input[name="is_period"]');
    const label = page.locator('.period-toggle-main');
    const labelBefore = (await label.textContent())?.trim();
    // The cycle-day node is replaced by a refresh, so a mark on it is lost.
    await page.locator('[data-dashboard-cycle-day]').evaluate((node) => {
      (node as HTMLElement & { staleMark?: boolean }).staleMark = true;
    });
    const refresh = page.waitForResponse(
      (response) =>
        response.request().method() === 'GET' &&
        new URL(response.url()).pathname === '/dashboard' &&
        response.request().resourceType() === 'fetch',
    );
    await toggle.setChecked(!(await toggle.isChecked()));
    await refresh;
    await expect
      .poll(() =>
        page
          .locator('[data-dashboard-cycle-day]')
          .evaluate((node) => (node as HTMLElement & { staleMark?: boolean }).staleMark === true),
      )
      .toBe(false);
    expect((await label.textContent())?.trim()).toBe(labelBefore);
  });

  test('an htmx Save of the dashboard form refreshes the status header', async ({ page }) => {
    await registerAndOnboardWithStartDaysAgo(page, 'dash-save-refresh', 10);
    await page.goto('/dashboard');

    await page.locator('[data-dashboard-cycle-day]').evaluate((node) => {
      (node as HTMLElement & { staleMark?: boolean }).staleMark = true;
    });
    const save = page.waitForResponse(
      (response) => response.request().method() === 'PATCH' || response.request().method() === 'PUT',
    );
    // Tick and submit in one task, before the autosave timer can take the change.
    await page.locator('[data-dashboard-save-form]').evaluate((form) => {
      const toggle = form.querySelector<HTMLInputElement>('input[name="is_period"]')!;
      toggle.checked = !toggle.checked;
      (form as HTMLFormElement).requestSubmit();
    });
    await save;
    await expect
      .poll(() =>
        page
          .locator('[data-dashboard-cycle-day]')
          .evaluate((node) => (node as HTMLElement & { staleMark?: boolean }).staleMark === true),
      )
      .toBe(false);
  });

  test('late-cycle quick links have a 24px hit area', async ({ page }) => {
    const anchor = await registerAndOnboardWithStartDaysAgo(page, 'dash-late-links', 60);
    for (const offset of [-84, -56, -28]) {
      await markCycleStartViaAPI(page, shiftISODate(anchor, offset));
    }
    await page.setViewportSize({ width: 375, height: 700 });
    await page.goto('/dashboard');

    const links = await page.locator('[data-dashboard-late-cycle-actions] .inline-link').all();
    expect(links.length).toBeGreaterThan(0);
    for (const link of links) {
      const box = await link.boundingBox();
      // 1.5rem lands a hair under 24 on some engines' subpixel rounding.
      expect(box!.height).toBeGreaterThanOrEqual(23.9);
    }
  });
});

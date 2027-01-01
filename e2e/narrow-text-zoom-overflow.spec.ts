import { expect, test, type Page } from './support/fixtures';
import {
  isoToday,
  markCycleStartViaAPI,
  registerAndOnboardWithStartDaysAgo,
  shiftISODate,
} from './support/stats-helpers';
import { pickInterfaceLanguage, saveInterfaceSettingsForm } from './support/settings-interface-helpers';
import { apiOriginHeader } from './support/auth-helpers';
import { SUPPORTED_LOCALES, type Locale } from './support/locale-helpers';
import { assertNoHorizontalOverflow } from './support/mobile-layout-helpers';

/**
 * Narrow phones at 200% text (WEB-441, WEB-442, WEB-439, WEB-496): the document
 * never scrolls sideways, and the danger-zone re-authentication row stacks its
 * field over its button instead of squeezing the two side by side.
 */
type Lang = Locale;

/** Near the catalogue's 40-character cap: about the longest name a symptom row carries. */
const LONG_SYMPTOM_NAME = 'Тянущая боль внизу живота и в пояснице';

/**
 * Four completed cycles. With `symptoms`, a built-in and a long custom symptom
 * are logged twice in the last cycle, so /stats renders the cycle chart's
 * "recent cycles" caption and every symptom panel's frequency (WEB-496).
 */
async function seedAccountWithCycles(
  page: Page,
  prefix: string,
  { lang = 'ru', symptoms = false }: { lang?: Lang; symptoms?: boolean } = {},
): Promise<void> {
  await registerAndOnboardWithStartDaysAgo(page, prefix, 60);
  const today = isoToday();
  // Cycles of 20, 19, 16 and 19 days. "Symptoms by phase" needs three an ovulation
  // can be placed in: 19 days or more at the default luteal length. The 16-day one
  // holds the flat readings below.
  for (const daysAgo of [80, 41, 25, 6]) {
    await markCycleStartViaAPI(page, shiftISODate(today, -daysAgo));
  }
  if (symptoms) {
    await page.goto('/dashboard');
    const csrf = (await page.locator('meta[name="csrf-token"]').getAttribute('content')) ?? '';
    const headers = { ...apiOriginHeader(page), 'X-CSRF-Token': csrf };
    const created = await page.request.post('/api/v1/symptoms', { headers, form: { name: LONG_SYMPTOM_NAME } });
    expect(created.status(), 'create the long custom symptom').toBeLessThan(400);

    await page.goto('/dashboard');
    const options = page.locator('fieldset[data-dashboard-section="symptoms"] input[name="symptom_ids"]');
    const builtInID = await options.first().getAttribute('value');
    // A rejected name comes back as a 2xx form partial, so the status alone does
    // not prove the symptom exists; the dashboard listing it does.
    const custom = page.locator(
      `fieldset[data-dashboard-section="symptoms"] label.choice-option:has-text("${LONG_SYMPTOM_NAME}") input[name="symptom_ids"]`,
    );
    await expect(custom, 'the long custom symptom was created').toHaveCount(1);
    const customID = await custom.getAttribute('value');
    expect(builtInID, 'the dashboard lists a built-in symptom').toMatch(/^\d+$/);
    expect(customID, 'the dashboard lists the custom symptom').toMatch(/^\d+$/);
    for (const daysAgo of [15, 12]) {
      const response = await page.request.put(`/api/v1/days/${shiftISODate(today, -daysAgo)}`, {
        headers: { ...headers, 'Content-Type': 'application/json' },
        data: { symptom_ids: [Number(builtInID), Number(customID)] },
      });
      expect(response.status(), `save symptoms ${daysAgo} days ago`).toBeLessThan(400);
    }
    // Enough logged sex days for the WEB-599 panel to draw its buckets.
    for (const [daysAgo, sexActivity] of [[50, 'protected'], [20, 'unprotected'], [10, 'protected']] as const) {
      const response = await page.request.put(`/api/v1/days/${shiftISODate(today, -daysAgo)}`, {
        headers: { ...headers, 'Content-Type': 'application/json' },
        data: { sex_activity: sexActivity },
      });
      expect(response.status(), `save sex activity ${daysAgo} days ago`).toBeLessThan(400);
    }
  }

  if (symptoms) {
    // Flat readings across the 16-day cycle: it completes without a thermal
    // shift, so its /stats row carries the "no shift" tag (WEB-593). The cycle's
    // first day is skipped: a PUT replaces the day and would drop its start mark.
    await page.goto('/dashboard');
    const csrf = (await page.locator('meta[name="csrf-token"]').getAttribute('content')) ?? '';
    const tracking = await page.request.patch('/api/v1/users/current/tracking', {
      headers: { ...apiOriginHeader(page), 'X-CSRF-Token': csrf, 'Content-Type': 'application/json' },
      data: {
        track_bbt: true,
        temperature_unit: 'c',
        track_cervical_mucus: false,
        hide_sex_chip: false,
        hide_cycle_factors: false,
        hide_notes_field: false,
        show_historical_phases: false,
      },
    });
    expect(tracking.status(), 'enable temperature tracking').toBeLessThan(400);
    for (let daysAgo = 40; daysAgo > 27; daysAgo -= 1) {
      const response = await page.request.put(`/api/v1/days/${shiftISODate(today, -daysAgo)}`, {
        headers: { ...apiOriginHeader(page), 'X-CSRF-Token': csrf, 'Content-Type': 'application/json' },
        data: { bbt: 36.2 },
      });
      expect(response.status(), `save a flat reading ${daysAgo} days ago`).toBeLessThan(400);
    }
  }

  await page.setViewportSize({ width: 375, height: 812 });
  await page.goto('/settings');
  // Re-picking the current language is not a change, and the form never submits.
  if ((await page.locator('html').getAttribute('lang')) === lang) {
    return;
  }
  const section = page.locator('#settings-interface');
  if ((await section.getAttribute('open')) === null) {
    await section.locator('summary').click();
  }
  await pickInterfaceLanguage(page, lang);
  await saveInterfaceSettingsForm(page, { expectSuccessFlash: true });
  await expect(page.locator('html')).toHaveAttribute('lang', lang);
}

/**
 * Symptom rows, in every /stats panel, whose frequency has dropped below the
 * name's box: at normal text it stays on the name's line, however long the name.
 */
async function frequenciesBelowTheirName(page: Page): Promise<{ rows: number; dropped: string[] }> {
  return page.evaluate(() => {
    const rows = Array.from(document.querySelectorAll<HTMLElement>('.stats-symptom-row, .phase-symptom-row')).filter(
      (row) => row.getClientRects().length > 0,
    );
    const dropped = rows
      .filter((row) => {
        const name = row.querySelector('.stats-symptom-name')?.getBoundingClientRect();
        const frequency = row.querySelector('.stats-symptom-frequency')?.getBoundingClientRect();
        return !name || !frequency || frequency.top >= name.bottom;
      })
      .map((row) => row.textContent?.replace(/\s+/g, ' ').trim() ?? '');
    return { rows: rows.length, dropped };
  });
}

/** Every collapsible section open too: the settings toggle rows only overflow expanded. */
async function zoomTextTo200(page: Page): Promise<void> {
  // E2E_ZOOM_FONT=Verdana (or Arial) forces the body face: the stack resolves to a different
  // face on Linux CI than on Windows, and a wider one overflows at 320px.
  await page.evaluate((face) => {
    if (face) document.body.style.fontFamily = face;
    document.documentElement.style.fontSize = '32px';
    document.querySelectorAll('details').forEach((section) => {
      section.open = true;
    });
  }, process.env.E2E_ZOOM_FONT ?? '');
}

async function horizontalOverflow(page: Page): Promise<{ scrollWidth: number; clientWidth: number; wide: string[] }> {
  return page.evaluate(() => {
    const root = document.documentElement;
    // Content clipped or scrolled by an ancestor (a scrolling pill row) cannot
    // widen the document; naming it would only bury the real offender.
    const contained = (el: Element): boolean => {
      for (let up = el.parentElement; up && up !== document.body; up = up.parentElement) {
        if (getComputedStyle(up).overflowX !== 'visible') return true;
      }
      return Boolean(el.closest('[data-settings-section-nav], .sr-only'));
    };
    const wide = Array.from(document.body.querySelectorAll<HTMLElement>('*'))
      .filter((el) => el.getBoundingClientRect().right > root.clientWidth + 1 && el.getClientRects().length > 0)
      .filter((el) => !contained(el))
      .slice(0, 5)
      .map((el) => `${el.tagName}.${el.className}`);
    // Text overhanging a box that itself fits (one unbreakable word) shows up
    // only on the text node, never on an element's rect.
    const walker = document.createTreeWalker(document.body, NodeFilter.SHOW_TEXT);
    const range = document.createRange();
    for (let node = walker.nextNode(); node && wide.length < 8; node = walker.nextNode()) {
      const parent = node.parentElement;
      if (!parent || getComputedStyle(parent).overflowX !== 'visible' || contained(parent)) continue;
      range.selectNodeContents(node);
      const box = range.getBoundingClientRect();
      if (box.width > 0 && box.right > root.clientWidth + 1) {
        wide.push(`${parent.tagName}.${parent.className} "${node.textContent?.trim().slice(0, 40)}"`);
      }
    }
    return { scrollWidth: root.scrollWidth, clientWidth: root.clientWidth, wide };
  });
}

/**
 * Words split across lines or running out of their control. The document-width
 * check cannot see either: a tab label broken a letter per line, or a mood name
 * overhanging its tile, still fits the viewport.
 *
 * A break at a hyphenation point is allowed where the element asks for
 * `hyphens: auto` (long symptom names at 320, owner decision 2026-12-18): the
 * word is re-laid with overflow-wrap and word-break off, so only the language's
 * hyphenation can break it, and it passes only if it breaks at the same places.
 */
async function brokenWords(page: Page, selectors: readonly string[]): Promise<{ controls: number; hits: string[] }> {
  return page.evaluate((sels) => {
    const range = document.createRange();
    const hits: string[] = [];
    let controls = 0;
    const breaks = (node: Text, start: number, end: number): string => {
      const tops: number[] = [];
      for (let i = start; i < end; i += 1) {
        range.setStart(node, i);
        range.setEnd(node, i + 1);
        const rect = Array.from(range.getClientRects()).find((r) => r.width > 0);
        tops.push(rect ? Math.round(rect.top) : NaN);
      }
      return tops.flatMap((top, i) => (i > 0 && top !== tops[i - 1] ? [i] : [])).join(',');
    };
    const hyphenated = (node: Text, start: number, end: number): boolean => {
      const parent = node.parentElement!;
      if (getComputedStyle(parent).hyphens !== 'auto') return false;
      const forced = breaks(node, start, end);
      const { overflowWrap, wordBreak } = parent.style;
      parent.style.overflowWrap = 'normal';
      parent.style.wordBreak = 'normal';
      const natural = breaks(node, start, end);
      parent.style.overflowWrap = overflowWrap;
      parent.style.wordBreak = wordBreak;
      return natural !== '' && natural === forced;
    };
    for (const sel of sels) {
      const els = Array.from(document.querySelectorAll<HTMLElement>(sel)).filter((el) => el.getClientRects().length > 0);
      controls += els.length;
      for (const el of els) {
        const box = el.getBoundingClientRect();
        const walker = document.createTreeWalker(el, NodeFilter.SHOW_TEXT);
        for (let node = walker.nextNode(); node; node = walker.nextNode()) {
          const parent = node.parentElement;
          if (!parent || parent.closest('.sr-only, [hidden]') || parent.getClientRects().length === 0) continue;
          for (const match of (node.textContent ?? '').matchAll(/\S+/g)) {
            range.setStart(node, match.index);
            range.setEnd(node, match.index + match[0].length);
            const lines = new Set(
              Array.from(range.getClientRects())
                .filter((rect) => rect.width > 0)
                .map((rect) => Math.round(rect.top)),
            );
            const word = range.getBoundingClientRect();
            if (lines.size > 1) {
              const end = match.index + match[0].length;
              if (!hyphenated(node as Text, match.index, end)) hits.push(`${sel}: "${match[0]}" split across lines`);
            }
            else if (word.width > 0 && (word.left < box.left - 1 || word.right > box.right + 1)) {
              hits.push(`${sel}: "${match[0]}" overhangs its control`);
            }
          }
        }
      }
    }
    return { controls, hits: Array.from(new Set(hits)).slice(0, 10) };
  }, selectors);
}

const WORD_CONTROLS: Record<string, readonly string[]> = {
  '/dashboard': [
    'nav.mobile-tabbar a',
    '.dashboard-entry-switch-option',
    '.period-toggle',
    "fieldset[data-dashboard-section='mood'] [data-mood-option]",
    "fieldset[data-dashboard-section='symptoms'] label.choice-option",
  ],
  '/calendar': [
    'nav.mobile-tabbar a',
    '.calendar-weekdays > span',
    '.calendar-cell:not(.calendar-cell-out)',
    '.day-panel-actions > *',
  ],
  '/stats': ['nav.mobile-tabbar a', '.stats-summary-tile', '.stats-overlay-toggle'],
  '/settings': ['nav.mobile-tabbar a', '.settings-interface-language-row'],
};

// Every language on every page: one long word in a single locale (Italian
// "Approfondimenti") was enough to widen the page.
const languages: readonly Lang[] = SUPPORTED_LOCALES;
const pages: { path: string; lang: Lang }[] = [
  ...['/stats', '/dashboard', '/calendar', '/settings'].flatMap((path) => languages.map((lang) => ({ path, lang }))),
];

for (const width of [320, 375]) {
  test.describe(`200% text at ${width}px`, () => {
    for (const { path, lang } of pages) {
      test(`${path} (${lang}) does not scroll sideways`, async ({ page }) => {
        test.slow();
        const stats = path === '/stats';
        await seedAccountWithCycles(page, `zoom-${width}-${lang}-${path.slice(1)}`, { lang, symptoms: stats });
        await page.setViewportSize({ width, height: 700 });
        await page.goto(path);
        if (stats) {
          // The WEB-496 offenders must be on the page, or the width check proves nothing.
          await expect(page.locator('[data-stats-recent-cycles-caption]')).toBeVisible();
          await expect(
            page.locator('[data-stats-last-cycle-symptoms] .stats-symptom-name', { hasText: LONG_SYMPTOM_NAME }),
          ).toBeVisible();
          await expect(page.locator('[data-sex-activity-bucket]').first()).toBeVisible();
          await expect(
            page.locator('.phase-symptom-row .stats-symptom-name', { hasText: LONG_SYMPTOM_NAME }).first(),
          ).toBeVisible();
          const { rows, dropped } = await frequenciesBelowTheirName(page);
          expect(rows, 'symptom rows rendered').toBeGreaterThan(1);
          expect(dropped, 'at normal text every frequency shares its name line').toEqual([]);
        }
        await zoomTextTo200(page);
        if (stats) {
          const tag = page.locator('[data-cycle-stack-no-shift]').first();
          await expect(tag, 'a no-shift cycle row is on the page').toBeVisible();
          const box = await tag.boundingBox();
          expect(box && box.x + box.width, 'the no-shift tag stays inside the viewport').toBeLessThanOrEqual(width);
        }

        const { scrollWidth, clientWidth, wide } = await horizontalOverflow(page);
        expect(scrollWidth, `document is wider than the viewport; offenders: ${wide.join(', ')}`).toBeLessThanOrEqual(
          clientWidth,
        );
        const tabbar = await page.locator('nav.mobile-tabbar').boundingBox();
        expect(tabbar && tabbar.x + tabbar.width, 'the tab bar stays inside the viewport').toBeLessThanOrEqual(width);

        // Every language at both widths; a long symptom name or period label
        // at 320 may break only where its language hyphenates it.
        const selectors = WORD_CONTROLS[path] ?? [];
        const { controls, hits } = await brokenWords(page, selectors);
        // A selector that matched nothing would pass about nothing.
        expect(controls, `word controls rendered: ${selectors.join(', ')}`).toBeGreaterThan(selectors.length);
        expect(hits, 'no word is split or runs out of its control').toEqual([]);
      });
    }
  });
}

for (const width of [320, 375]) {
  test(`each logged-day dot on the recent-cycles stack fits its own day cell at ${width}px (WEB-644)`, async ({ page }) => {
    await seedAccountWithCycles(page, `stack-dot-${width}`, { symptoms: true });
    await page.setViewportSize({ width, height: 700 });
    await page.goto('/stats');
    const cells = page.locator('.stats-cycle-stack-band .stats-cycle-stack-day[data-logged="true"]');
    await expect(cells.first()).toBeVisible();
    const overflowing = await cells.evaluateAll((els) =>
      els.flatMap((el) => {
        const cell = el.getBoundingClientRect().width;
        const dot = parseFloat(getComputedStyle(el, '::before').width);
        return dot > cell ? [`dot ${dot}px in a ${cell}px cell`] : [];
      }),
    );
    expect(overflowing.slice(0, 5), 'a dot wider than its cell runs into its neighbours').toEqual([]);
  });
}

test('the danger-zone password rows stack the field over the button on a phone (WEB-439)', async ({ page }) => {
  await seedAccountWithCycles(page, 'zoom-danger-rows');
  await page.setViewportSize({ width: 320, height: 700 });
  await page.goto('/settings');
  const danger = page.locator('#settings-danger-zone');
  if ((await danger.count()) > 0 && (await danger.getAttribute('open')) === null) {
    await danger.locator('summary').click();
  }

  for (const id of ['settings-clear-data-password', 'settings-delete-password']) {
    const input = page.locator(`#${id}`);
    await input.scrollIntoViewIfNeeded();
    const geometry = await input.evaluate((el) => {
      const row = el.closest('.settings-form-actions')!;
      const button = row.querySelector<HTMLElement>('button[type="submit"]')!;
      const field = el.getBoundingClientRect();
      const action = button.getBoundingClientRect();
      return {
        // Painted, not spelled: a class name left in the markup with no rule behind
        // it still lays the row out as a block and would pass the geometry alone.
        fieldBasis: getComputedStyle(el.closest('.settings-reauth-field')!).flexBasis,
        fieldWidth: field.width,
        rowWidth: row.getBoundingClientRect().width,
        fieldBottom: field.bottom,
        buttonTop: action.top,
        buttonHeight: action.height,
      };
    });
    expect(geometry.fieldBasis, `${id} wrapper claims the whole line`).toBe('100%');
    expect(geometry.fieldWidth, `${id} takes the row`).toBeGreaterThan(geometry.rowWidth * 0.7);
    expect(geometry.buttonTop, `${id} button sits below the field`).toBeGreaterThanOrEqual(geometry.fieldBottom);
    expect(geometry.buttonHeight, `${id} button is not stretched into an oval`).toBeLessThan(70);
  }
});

for (const width of [320, 390]) {
  test(`a long destructive confirm label sits beside Cancel or stacks under it, never as a lone wrapped button at ${width}px (WEB-644)`, async ({
    page,
  }) => {
    await seedAccountWithCycles(page, `confirm-actions-${width}`);
    await page.setViewportSize({ width, height: 700 });
    await page.goto('/dashboard');
    // The accept label is set by the dialog's script from the trigger; the long
    // 2FA-disable wording is stood in for here so the layout is what is measured.
    await page.evaluate(() => {
      const modal = document.getElementById('confirm-modal')!;
      modal.classList.remove('hidden');
      document.getElementById('confirm-modal-accept')!.textContent =
        'Disable two-factor authentication and sign out everywhere';
    });
    const cancel = (await page.locator('#confirm-modal-cancel').boundingBox())!;
    const accept = (await page.locator('#confirm-modal-accept').boundingBox())!;
    const sideBySide = Math.abs(cancel.y - accept.y) < 4;
    if (sideBySide) {
      expect(accept.x, 'the pair shares one row, Cancel first').toBeGreaterThan(cancel.x);
    } else {
      // Stacked: both take the row's full width, so neither is a stray narrow button.
      expect(Math.abs(cancel.x - accept.x), 'stacked buttons share a left edge').toBeLessThan(2);
      expect(Math.abs(cancel.width - accept.width), 'stacked buttons share a width').toBeLessThan(2);
    }
    expect(accept.x + accept.width, 'the confirm button stays inside the viewport').toBeLessThanOrEqual(width);
  });
}

// The longest phase names are Russian and German. On a phone the phase tile
// takes a full row of the summary grid, so the name never breaks inside half a
// row and no stray letter is left on a line of its own (WEB-644).
for (const lang of ['ru', 'de'] as const) {
  for (const width of [320, 390, 412]) {
    test(`the stats phase tile keeps its name whole on a full row (${lang}, ${width}px) (WEB-644)`, async ({ page }) => {
      await seedAccountWithCycles(page, `phase-tile-${lang}-${width}`, { lang });
      await page.setViewportSize({ width, height: 800 });
      await page.goto('/stats');
      const phase = page.locator('[data-stats-current-phase]').first();
      await expect(phase).toBeVisible();

      const geometry = await page.evaluate(() => {
        const name = document.querySelector<HTMLElement>('[data-stats-current-phase]')!;
        const tile = name.closest<HTMLElement>('.stats-summary-tile')!;
        const grid = tile.parentElement!.getBoundingClientRect();
        const box = tile.getBoundingClientRect();
        const range = document.createRange();
        const split: string[] = [];
        const walker = document.createTreeWalker(name, NodeFilter.SHOW_TEXT);
        for (let node = walker.nextNode(); node; node = walker.nextNode()) {
          for (const match of (node.textContent ?? '').matchAll(/\S+/g)) {
            range.setStart(node, match.index);
            range.setEnd(node, match.index + match[0].length);
            const lines = new Set(Array.from(range.getClientRects()).map((rect) => Math.round(rect.top)));
            if (lines.size > 1) split.push(match[0]);
          }
        }
        return { tileWidth: box.width, gridWidth: grid.width, right: box.right, split };
      });
      expect(geometry.tileWidth, 'the phase tile takes the whole grid row').toBeGreaterThanOrEqual(geometry.gridWidth - 1);
      expect(geometry.right, 'the phase tile stays inside the viewport').toBeLessThanOrEqual(width);
      expect(geometry.split, 'no phase word is broken across lines').toEqual([]);
      await assertNoHorizontalOverflow(page);
    });
  }
}

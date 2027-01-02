import { expect, test, type Page } from './support/fixtures';
import {
  completeOnboardingIfPresent,
  continueFromRecoveryCode,
  createCredentials,
  expectInlineRegisterRecoveryStep,
  readRecoveryCode,
  registerOwnerViaUI,
} from './support/auth-helpers';
import {
  applyTheme,
  expectTextContrastAA,
  measureOverlayContrast,
  measureTextContrast,
} from './support/contrast-helpers';
import { openLanguageMenu } from './support/language-helpers';
import { revealSettingsSection } from './support/settings-section-helpers';
import { isoToday, markCycleStart, shiftISODate } from './support/stats-helpers';
import { setRequestTimezoneFromBrowser } from './support/timezone-helpers';

/**
 * WCAG 2.2 AA 2.5.8: a pointer target must be at least 24 CSS pixels in both
 * directions unless an exception applies, and none does for a standalone slider.
 */
const WCAG_MINIMUM_TARGET_PX = 24;

const THEMES = ['light', 'dark'] as const;

async function registerOwnerAndReachDashboard(page: Page, prefix: string): Promise<void> {
  const credentials = createCredentials(prefix);

  await registerOwnerViaUI(page, credentials);
  await expectInlineRegisterRecoveryStep(page);
  await readRecoveryCode(page);
  await continueFromRecoveryCode(page);
  await completeOnboardingIfPresent(page);
  await setRequestTimezoneFromBrowser(page);

  await page.goto('/dashboard');
  await expect(page).toHaveURL(/\/dashboard$/);
}

/** Presses Tab through a page and names each stop without an accessible name or a change that shows the focus. */
async function walkTabStops(page: Page): Promise<{ stops: number; faults: string[] }> {
  const cdp = await page.context().newCDPSession(page);
  await page.evaluate(() => {
    document.querySelectorAll('details').forEach((section) => {
      section.open = true;
    });
    // What can show the focus: the control, the chip beside a hidden radio, its label.
    const look = (node: Element): string =>
      [node, node.nextElementSibling, node.closest('label')]
        .map((part) => {
          const style = part ? getComputedStyle(part) : null;
          const outline =
            style && style.outlineStyle !== 'none'
              ? `${style.outlineStyle} ${style.outlineWidth} ${style.outlineColor}`
              : '';
          return style ? `${outline}|${style.boxShadow}` : '';
        })
        .join('/');
    const atRest = new Map<Element, string>();
    document.querySelectorAll('a, button, input, select, textarea, summary, [tabindex]').forEach((node) => {
      atRest.set(node, look(node));
    });
    const walk = { stops: new Set<Element>(), dark: [] as string[] };
    Object.assign(window, { __walk: walk });
    document.addEventListener('focusin', (event) => {
      const node = event.target as Element;
      if (walk.stops.has(node)) {
        return;
      }
      walk.stops.add(node);
      if (look(node) === atRest.get(node)) {
        walk.dark.push(`${node.localName} ${node.id || node.getAttribute('name') || node.textContent?.trim()}`);
      }
    });
    window.scrollTo(0, 0);
  });

  // One reading of the tree holds every name: asking at each stop costs minutes.
  const faults: string[] = [];
  const { nodes } = await cdp.send('Accessibility.getFullAXTree');
  for (const node of nodes) {
    const focusable = node.properties?.some((property) => property.name === 'focusable' && property.value.value);
    // The main part takes the focus from the skip link; it is a landmark, not a control.
    const isPage = ['RootWebArea', 'main'].includes(String(node.role?.value));
    if (node.ignored || isPage || !focusable || String(node.name?.value ?? '').trim() || !node.backendDOMNodeId) {
      continue;
    }
    const { node: element } = await cdp.send('DOM.describeNode', { backendNodeId: node.backendDOMNodeId });
    faults.push(`${element.localName} ${(element.attributes ?? []).join(' ').slice(0, 60)} has no name`);
  }
  await cdp.detach();

  const reached = () =>
    page.evaluate(() => {
      const { stops, dark } = (window as unknown as { __walk: { stops: Set<Element>; dark: string[] } }).__walk;
      return { stops: stops.size, dark };
    });
  let found = await reached();
  for (let before = -1; found.stops > before; ) {
    before = found.stops;
    for (let press = 0; press < 20; press += 1) {
      await page.keyboard.press('Tab');
    }
    found = await reached();
  }
  return { stops: found.stops, faults: [...faults, ...found.dark.map((where) => `${where} does not show the focus`)] };
}

test.describe('WCAG AA audit regressions', () => {
  // Seen here: a control without a name, and a focus that paints nothing. Not
  // seen: whether a name is a good one, and what a screen reader says and when.
  test('every stop of the Tab key has a name and shows the focus', async ({ page }) => {
    test.slow();
    await registerOwnerAndReachDashboard(page, 'a11y-tab-stops');
    await page.emulateMedia({ reducedMotion: 'reduce' });
    await page.setViewportSize({ width: 1280, height: 900 });

    for (const path of ['/dashboard', '/calendar', '/stats', '/settings', '/settings/2fa', '/privacy']) {
      await page.goto(path);
      const { stops, faults } = await walkTabStops(page);
      expect.soft(faults, path).toEqual([]);
      expect(stops, `${path}: the walk reached the page's controls`).toBeGreaterThan(5);
    }

    // The walk sees what it is for: two broken controls are both reported.
    await page.evaluate(() => {
      for (const id of ['nameless', 'ringless']) {
        const button = document.createElement('button');
        button.id = id;
        document.querySelector('main')?.prepend(button);
      }
      const ringless = document.querySelector<HTMLElement>('#ringless');
      ringless?.append('Press');
      ringless?.style.setProperty('outline', 'none', 'important');
      ringless?.style.setProperty('box-shadow', 'none', 'important');
      (document.activeElement as HTMLElement | null)?.blur();
    });
    const broken = await walkTabStops(page);
    expect(broken.faults).toEqual(['button id nameless has no name', 'button ringless does not show the focus']);
  });

  test('the pre-auth active language pill clears WCAG AA text contrast in both themes', async ({
    page,
  }) => {
    // Auth-free: the switcher is on the login page, which is where the finding
    // was measured (1.98:1 in light, 3.35:1 in dark, on an 11.5px label).
    await page.goto('/login');
    await expect(page).toHaveURL(/\/login$/);
    await openLanguageMenu(page);

    for (const theme of THEMES) {
      await applyTheme(page, theme);
      // Both gradient stops are solid colours, so each is a background the label
      // really sits on and each has to clear the bar on its own.
      await expectTextContrastAA(
        page,
        '.lang-switch .lang-link-active',
        `active language pill (${theme})`
      );
    }
  });

  test('the contrast helper normalises a same-colour gradient instead of missing the failure', async ({
    page,
  }) => {
    // The counterexample: white text on a background-image gradient whose two
    // stops are both opaque white. `measureTextContrast` must flatten the
    // gradient stop and report the true 1:1 ratio (WCAG's worst case) rather
    // than treating an unmatched or dropped background-image as "no
    // background of its own" (which throws) or silently as compliant. This is
    // a helper contract test, not a rendered app page — a minimal document is
    // enough to exercise `backgroundStops`' regex extraction and
    // `flattenOver`'s compositing on a real computed style.
    await page.setContent(`
      <style>
        .swatch {
          display: inline-block;
          padding: 4px;
          color: rgb(255, 255, 255);
          background-color: transparent;
          background-image: linear-gradient(rgb(255, 255, 255), rgb(255, 255, 255));
        }
      </style>
      <span class="swatch">white on a white gradient</span>
    `);

    const measurement = await measureTextContrast(page.locator('.swatch'), 'white-on-white gradient');
    expect(measurement, 'a rendered, non-empty background must be measurable').not.toBeNull();
    // Exact equality, not a tolerance: both stops flatten to the same colour
    // as the text, so contrastRatio's (max+0.05)/(min+0.05) collapses to
    // (a+0.05)/(a+0.05) with no floating-point remainder.
    expect(measurement!.worstRatio).toBe(1);
    for (const stop of measurement!.stops) {
      expect(stop.ratio).toBe(1);
    }
  });

  test('the overlay contrast helper refuses an overlay that paints nothing', async ({ page }) => {
    await page.setContent(`
      <style>
        .cell {
          display: inline-block;
          width: 20px;
          height: 20px;
          background-color: rgb(255, 255, 255);
        }
        .blank { background-image: linear-gradient(rgba(0, 0, 0, 0), rgba(0, 0, 0, 0)); }
        .hatch { background-image: linear-gradient(rgba(0, 0, 0, 0), rgb(0, 0, 0)); }
      </style>
      <span class="cell blank"></span><span class="cell hatch"></span>
    `);

    await expect(measureOverlayContrast(page.locator('.blank'), 'blank overlay')).rejects.toThrow(
      /nothing was measured/
    );
    const hatch = await measureOverlayContrast(page.locator('.hatch'), 'hatch overlay');
    expect(hatch.stops, 'only the painted stop is measured').toHaveLength(1);
    expect(hatch.worstRatio).toBeCloseTo(21, 5);
  });

  test('calendar phase cells keep day numbers above WCAG AA in both themes', async ({ page }) => {
    test.slow();

    await registerOwnerAndReachDashboard(page, 'a11y-calendar-contrast');
    await page.setViewportSize({ width: 1280, height: 900 });

    // completeOnboardingIfPresent has already recorded the current cycle's start,
    // with its period days, at today-3; any later start would replace it as the
    // current cycle. The window is withheld until three cycles have been
    // observed, so three earlier starts are seeded, each exactly one 28-day cycle
    // before the next: that is the length the account settings already carry. On the 28/14
    // defaults (models.DefaultPeriodLength=5, the unexported
    // defaultLutealPhaseDays=14 in internal/services/cycles.go)
    // CalcOvulationDay(28, 14) predicts ovulation on cycle day 14, and
    // PredictCycleWindow's fertile window is the five days before it through
    // ovulation itself, cycle days 9-14 (today+5..today+10).
    //
    // The grid renders only the viewed month padded to whole weeks, and a
    // completed cycle's phases are not painted by default, so each phase is
    // asserted in the month that holds it (#620): the period in the current
    // start's month, the window in today+7's. One month cannot hold both near a
    // month's end: on 2026-09-30 the start was Sep 27 and the window Oct 4-9,
    // past the September grid's last cell (Oct 3). Padding cells from the
    // neighbouring months are excluded: whether any carries a phase depends on
    // the run date, and their faded style is not the one under test.
    const currentStartISO = shiftISODate(isoToday(), -3);
    for (const cyclesBack of [3, 2, 1]) {
      await markCycleStart(page, shiftISODate(currentStartISO, -28 * cyclesBack));
    }

    const views = [
      {
        month: currentStartISO.slice(0, 7),
        selector: '.calendar-cell-period:not(.calendar-cell-out)',
        label: 'period cell',
      },
      {
        month: shiftISODate(isoToday(), 7).slice(0, 7),
        selector: '.calendar-cell-fertile:not(.calendar-cell-out)',
        label: 'fertile cell',
      },
    ];
    for (const view of views) {
      await page.goto(`/calendar?month=${view.month}`);
      await expect(page).toHaveURL(new RegExp(`/calendar\\?month=${view.month}`));
      await expect(page.locator(view.selector).first()).toBeVisible();

      for (const theme of THEMES) {
        await applyTheme(page, theme);
        // The cell inherits the very colour `.calendar-day-number` paints, and it
        // is the element that carries the phase fill, so measuring the cell is
        // measuring the day number against its own background — flattened, which
        // is what a reader sees: the phase colours are laid down at 0.16-0.37
        // alpha, never at full strength.
        await expectTextContrastAA(page, view.selector, `${view.label} (${theme})`);
      }
    }
  });

  test('selected choice tiles clear WCAG AA text contrast in both themes', async ({ page }) => {
    test.slow();

    await registerOwnerAndReachDashboard(page, 'a11y-tile-contrast');
    await page.setViewportSize({ width: 1280, height: 900 });

    for (const theme of THEMES) {
      await applyTheme(page, theme);
      // The mood chip shares the selected-tile declaration; checking the radio
      // in place reaches the :checked fill without saving a day. It is set
      // after the theme, because applying a theme reloads the page.
      await page.evaluate(() => {
        const radio = document.querySelector('input[name="mood"][value="3"]');
        if (radio instanceof HTMLInputElement) {
          radio.checked = true;
        }
      });
      await expectTextContrastAA(
        page,
        '.choice-input:checked + .chip-round',
        `selected mood chip (${theme})`
      );
    }

    await page.goto('/settings');
    await expect(page).toHaveURL(/\/settings(#[\w-]+)?$/);
    for (const theme of THEMES) {
      await applyTheme(page, theme);
      // Goal, pregnancy test, BBT unit, first day of week, language and theme
      // all render this tile, so one selector covers every selected state. A
      // wide screen shows one settings card at a time (a hidden tile is not
      // measured), so each card holding such tiles is brought up in turn.
      for (const sectionId of ['settings-cycle', 'settings-tracking', 'settings-interface']) {
        await revealSettingsSection(page, sectionId);
        await expectTextContrastAA(
          page,
          `#${sectionId} .choice-input:checked + .chip-stack`,
          `selected choice tile in ${sectionId} (${theme})`
        );
      }
    }
  });

  test('cycle sliders offer a pointer target of at least 24px', async ({ page }) => {
    await registerOwnerAndReachDashboard(page, 'a11y-slider-target');
    await page.setViewportSize({ width: 1280, height: 900 });

    await page.goto('/settings');
    await expect(page).toHaveURL(/\/settings(#[\w-]+)?$/);

    const sliders = page.locator('#settings-cycle input[type="range"]');
    const count = await sliders.count();
    expect(count, 'expected the cycle section to render its length sliders').toBeGreaterThan(0);

    for (let index = 0; index < count; index += 1) {
      const slider = sliders.nth(index);
      const id = await slider.getAttribute('id');
      const box = await slider.boundingBox();
      expect(box, `slider ${id} must have a visible box`).not.toBeNull();
      expect(
        box!.height,
        `slider ${id} is ${box!.height}px tall; WCAG 2.2 AA 2.5.8 needs ${WCAG_MINIMUM_TARGET_PX}px`
      ).toBeGreaterThanOrEqual(WCAG_MINIMUM_TARGET_PX);
      // The rail itself stays thin on purpose — only the hit area grew — so the
      // thumb must still be drawn inside the target it belongs to.
      expect(box!.width).toBeGreaterThanOrEqual(WCAG_MINIMUM_TARGET_PX);
    }
  });

  test('the closed confirm dialog is out of the accessibility tree', async ({ page }) => {
    await registerOwnerAndReachDashboard(page, 'a11y-confirm-closed');

    // The dialog's buttons are captionless until it opens, which reads like two
    // unnamed controls. They are not exposed: only a real browser can settle
    // that the closed dialog computes to display:none.
    const modal = page.locator('#confirm-modal');
    await expect(modal).toHaveCSS('display', 'none');
    await expect(modal).toHaveAttribute('aria-hidden', 'true');
    await expect(page.locator('#confirm-modal-cancel')).toBeHidden();
    await expect(page.locator('#confirm-modal-accept')).toBeHidden();
  });
});

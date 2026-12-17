import { at } from './support/defined';
import { openSettingsSection } from './support/settings-section-helpers';
import { expect, test, type Page } from './support/fixtures';
import { acceptCycleStartConfirms, mutatingRequestsDuring } from './support/confirm-dialog-helpers';
import {
  completeOnboardingIfPresent,
  continueFromRecoveryCode,
  createCredentials,
  expectInlineRegisterRecoveryStep,
  readRecoveryCode,
  registerOwnerViaUI,
} from './support/auth-helpers';
import { applyTheme, expectTextContrastAA } from './support/contrast-helpers';
import {
  assertNoHorizontalOverflow,
  expectCalendarMonthFitsMobileViewport,
  expectElementAboveMobileTabbar,
  expectOpaqueMobileTabbar,
  expectPageBottomClearsMobileTabbar,
  expectVisibleFocusIndicator,
  openLongestCalendarMonth,
} from './support/mobile-layout-helpers';
import {
  markCycleStart,
  openCalendarDayEditor,
  registerOwnerAndEnableIrregularMode,
  saveBBTOnDay,
  saveCycleFactorOnDay,
  saveDayEditorForm,
  shiftISODate,
  todayISOFromDashboard,
} from './support/stats-helpers';

async function registerOwnerAndReachDashboard(page: Page, prefix: string): Promise<void> {
  const credentials = createCredentials(prefix);

  await registerOwnerViaUI(page, credentials);
  await expectInlineRegisterRecoveryStep(page);
  await readRecoveryCode(page);
  await continueFromRecoveryCode(page);
  await completeOnboardingIfPresent(page);

  await page.goto('/dashboard');
  await expect(page).toHaveURL(/\/dashboard$/);
}

async function seedStatsInsightState(page: Page, prefix: string): Promise<void> {
  // The current cycle opens at onboarding, 8 days back; see
  // registerOwnerAndEnableIrregularMode for why it is not moved there later.
  await registerOwnerAndEnableIrregularMode(page, prefix, 8);

  const today = await todayISOFromDashboard(page);
  const cycleStarts = [-112, -84, -56, -28].map((offset) => shiftISODate(today, offset));

  for (const cycleStart of cycleStarts) {
    await markCycleStart(page, cycleStart);
  }

  await saveCycleFactorOnDay(page, shiftISODate(at(cycleStarts, 0), 2), 'stress');
  await saveCycleFactorOnDay(page, shiftISODate(at(cycleStarts, 1), 2), 'travel');
  await saveCycleFactorOnDay(page, shiftISODate(at(cycleStarts, 2), 2), 'stress');

  const currentCycleStart = shiftISODate(today, -8);

  const bbtDays = [0, 1, 2, 3, 4].map((offset) => shiftISODate(currentCycleStart, offset));
  const bbtValues = ['36.40', '36.45', '36.50', '36.55', '36.60'];
  for (let index = 0; index < bbtDays.length; index += 1) {
    await saveBBTOnDay(page, at(bbtDays, index), at(bbtValues, index));
  }
}

async function assertHeadingStructure(page: Page, label: string): Promise<void> {
  const result = await page.evaluate(() => {
    const nodes = Array.from(
      document.querySelectorAll('main h1, main h2, main h3, main h4, main h5, main h6'),
    );
    const levels = nodes.map((node) => Number(node.tagName[1]));
    const h1Count = levels.filter((level) => level === 1).length;
    let skipsLevel = false;
    let previous = 0;
    for (const level of levels) {
      if (previous !== 0 && level > previous + 1) skipsLevel = true;
      previous = level;
    }
    return { h1Count, skipsLevel, levels };
  });
  expect(result.h1Count, `${label} must have exactly one <h1> (levels: ${result.levels.join(',')})`).toBe(1);
  expect(
    result.skipsLevel,
    `${label} must not skip a heading level (levels: ${result.levels.join(',')})`,
  ).toBe(false);
}

test.describe('Visual and accessibility regressions', () => {
  test('mobile dashboard, settings, and privacy stay within the viewport and above the tabbar', async ({
    page,
  }) => {
    await registerOwnerAndReachDashboard(page, 'visual-mobile-layout');
    await page.setViewportSize({ width: 390, height: 844 });

    await page.goto('/dashboard');
    await expect(page).toHaveURL(/\/dashboard$/);
    await assertNoHorizontalOverflow(page);
    // The autosave row renders nothing while idle — the journal is autosave-only
    // and says so only when it has something to report — so the lowest control
    // of the day form is the anchor for the tabbar clearance.
    const dashboardLowestAction = page.locator('[data-dashboard-cycle-start-button]');
    await dashboardLowestAction.scrollIntoViewIfNeeded();
    await expectElementAboveMobileTabbar(page, dashboardLowestAction);

    await page.goto('/settings');
    await expect(page).toHaveURL(/\/settings(#[\w-]+)?$/);
    await assertNoHorizontalOverflow(page);
    // Settings cards are disclosures at this width and arrive closed, so the
    // clearance is measured where it can actually fail: with the section open.
    // Asserting it against a collapsed card would measure nothing and stay
    // green through any amount of overlap.
    const trackingSection = page.locator('#settings-tracking');
    await expect(trackingSection).toHaveJSProperty('open', false);
    await trackingSection.locator('summary').click();
    await expect(trackingSection).toHaveJSProperty('open', true);
    const trackingSave = page.locator('[data-settings-tracking-save]');
    await trackingSave.scrollIntoViewIfNeeded();
    await expectElementAboveMobileTabbar(page, trackingSave);

    await page.goto('/privacy?back=%2Fsettings');
    await expect(page).toHaveURL(/\/privacy\?back=%2Fsettings$/);
    await assertNoHorizontalOverflow(page);
    const sourceLink = page.locator('a[href="https://github.com/ovumcy/ovumcy-web"]');
    await sourceLink.scrollIntoViewIfNeeded();
    await expectElementAboveMobileTabbar(page, sourceLink);
  });

  test('mobile calendar shows a whole month, header included, without scrolling', async ({
    page,
  }) => {
    await registerOwnerAndReachDashboard(page, 'visual-calendar-density');
    await page.setViewportSize({ width: 390, height: 844 });

    await openLongestCalendarMonth(page);
    await assertNoHorizontalOverflow(page);
    await expectCalendarMonthFitsMobileViewport(page);
  });

  test('200% zoom keeps tabbar labels inside their tabs and the import field inside its card', async ({
    page,
  }) => {
    await registerOwnerAndReachDashboard(page, 'visual-zoom-reflow');
    // Text-only zoom (a browser's "larger text" setting) scales the root font
    // size and leaves the viewport alone; 320px is the narrowest supported phone.
    for (const width of [375, 320]) {
      await page.setViewportSize({ width, height: 700 });
      await page.goto('/settings');
      await page.evaluate(() => {
        document.documentElement.style.fontSize = '200%';
      });
      await page.locator('#settings-import summary').click();
      await assertNoHorizontalOverflow(page);

      const fit = await page.evaluate(() => {
        const input = document.querySelector<HTMLElement>('#settings-import-file');
        const box = input?.parentElement?.getBoundingClientRect();
        const rect = input?.getBoundingClientRect();
        // The painted text, not the box: a label spilling into its neighbour
        // leaves scrollWidth untouched when the box itself is clipped to the column.
        const labels = Array.from(document.querySelectorAll<HTMLElement>('.mobile-tabbar-link')).map(
          (link) => {
            const range = document.createRange();
            range.selectNodeContents(link);
            const text = range.getBoundingClientRect();
            const box = link.getBoundingClientRect();
            return Math.max(box.left - text.left, text.right - box.right, 0);
          },
        );
        return {
          inputOverflow: rect && box ? rect.right - box.right : 0,
          labelOverflow: Math.max(...labels),
        };
      });
      expect(fit.inputOverflow, `import field overflows its card at ${width}px`).toBeLessThanOrEqual(1);
      expect(fit.labelOverflow, `a tabbar label overflows its tab at ${width}px`).toBeLessThanOrEqual(1);
    }
  });

  test('mobile tabbar paints opaquely in both themes and page bottoms clear it', async ({
    page,
  }) => {
    await registerOwnerAndReachDashboard(page, 'visual-tabbar-opacity');
    await page.setViewportSize({ width: 390, height: 844 });

    const html = page.locator('html');
    const footerPrivacyLink = page.locator('footer a[href^="/privacy"]');

    for (const theme of ['light', 'dark'] as const) {
      await page.evaluate((value) => {
        window.localStorage.setItem('ovumcy_theme', value);
      }, theme);

      for (const path of ['/dashboard', '/calendar', '/stats']) {
        await page.goto(path);
        await expect(page).toHaveURL(new RegExp(`${path}$`));
        await expect(html).toHaveAttribute('data-theme', theme);

        await expectOpaqueMobileTabbar(page);
        await expectPageBottomClearsMobileTabbar(page, footerPrivacyLink);
      }
    }
  });

  test('primary navigation and actions show visible focus indicators', async ({
    page,
  }) => {
    await registerOwnerAndReachDashboard(page, 'visual-focus');
    await page.setViewportSize({ width: 1280, height: 900 });

    // Sign-out lives in the account card, which a wide screen shows only on request.
    await openSettingsSection(page, 'settings-account');
    await expect(page).toHaveURL(/\/settings(#[\w-]+)?$/);

    const brandMark = page.locator('a.brand-mark');
    const todayLink = page.locator('nav.sm\\:flex a[href="/dashboard"]').first();
    const settingsGear = page.locator('[data-header-settings-link]');
    const logoutButton = page.locator('[data-settings-sign-out] button[type="submit"]');

    await brandMark.focus();
    await expect(brandMark).toBeFocused();
    await expectVisibleFocusIndicator(brandMark);

    await todayLink.focus();
    await expect(todayLink).toBeFocused();
    await expectVisibleFocusIndicator(todayLink);

    await settingsGear.focus();
    await expect(settingsGear).toBeFocused();
    await expectVisibleFocusIndicator(settingsGear);

    await logoutButton.focus();
    await expect(logoutButton).toBeFocused();
    await expectVisibleFocusIndicator(logoutButton);
  });

  test('skip-to-content link appears on focus and moves focus into main content', async ({
    page,
  }) => {
    await registerOwnerAndReachDashboard(page, 'visual-skip-link');
    await page.setViewportSize({ width: 1280, height: 900 });

    await page.goto('/dashboard');
    await expect(page).toHaveURL(/\/dashboard$/);

    const skipLink = page.locator('a.skip-link');
    // Visually parked off-screen until focused — this is CSS behavior only a
    // real browser can verify (the jsdom unit suite cannot see it).
    await expect(skipLink).toHaveCSS('position', 'absolute');
    const hiddenBox = await skipLink.boundingBox();
    expect(hiddenBox === null || hiddenBox.y < 0).toBeTruthy();

    // First Tab from a fresh page lands on the skip link and reveals it.
    await page.keyboard.press('Tab');
    await expect(skipLink).toBeFocused();
    const visibleBox = await skipLink.boundingBox();
    expect(visibleBox).not.toBeNull();
    expect(visibleBox!.y).toBeGreaterThanOrEqual(0);

    // Activating it moves focus into the main landmark, past the header.
    await page.keyboard.press('Enter');
    await expect(page.locator('#main-content')).toBeFocused();
  });

  test('logout confirm dialog traps Tab and restores focus on dismiss', async ({
    page,
  }) => {
    await registerOwnerAndReachDashboard(page, 'visual-focus-trap');
    await page.setViewportSize({ width: 1280, height: 900 });

    await openSettingsSection(page, 'settings-account');
    const logoutButton = page.locator('[data-settings-sign-out] button[type="submit"]');
    await logoutButton.click();

    const modal = page.locator('#confirm-modal');
    await expect(modal).toBeVisible();
    await expect(page.locator('#confirm-modal-cancel')).toBeFocused();

    // Native Tab order must cycle inside the dialog: cancel -> accept ->
    // back to cancel, never into the page behind the backdrop.
    await page.keyboard.press('Tab');
    await expect(page.locator('#confirm-modal-accept')).toBeFocused();
    await page.keyboard.press('Tab');
    await expect(page.locator('#confirm-modal-cancel')).toBeFocused();
    await page.keyboard.press('Shift+Tab');
    await expect(page.locator('#confirm-modal-accept')).toBeFocused();

    // Escape closes the dialog, returns focus to the invoking button, and must
    // not release the logout it gated. A URL assertion is already true the moment
    // it runs, so record what the page puts on the wire across the whole window
    // and close it on a reload: a surviving session still serves /dashboard,
    // whereas an escaped logout would redirect to /login.
    const escapedLogouts = await mutatingRequestsDuring(
      page,
      (pathname) => pathname === '/logout',
      async () => {
        await page.keyboard.press('Escape');
        await expect(modal).toBeHidden();
        await expect(logoutButton).toBeFocused();

        await page.reload();
        await expect(page).toHaveURL(/\/settings(#[\w-]+)?$/);
      }
    );
    expect(escapedLogouts, 'dismissing the logout dialog must issue no logout').toEqual([]);
  });

  test('stats insight state stays readable on mobile and exposes accessible summaries', async ({
    page,
  }) => {
    test.slow();

    await seedStatsInsightState(page, 'visual-stats-mobile');
    await page.setViewportSize({ width: 390, height: 844 });

    await page.goto('/stats');
    await expect(page).toHaveURL(/\/stats$/);
    await assertNoHorizontalOverflow(page);
    await expect(page.locator('[data-stats-factor-context]')).toBeVisible();
    await expect(page.locator('#cycle-chart')).toBeVisible();
    await expect(page.locator('#cycle-chart')).toHaveAttribute('role', 'img');
    await expect(page.locator('#stats-cycle-trend-summary')).toBeVisible();

    // Unconditional: the seed saves five BBT readings inside the current cycle,
    // so HasCurrentCycleBBTChart is true and the summary the chart's
    // aria-describedby points at must be there. Guarding it on count > 0 made a
    // missing panel indistinguishable from a rendered one.
    await expect(page.locator('#stats-bbt-summary')).toBeVisible();

    const cycleSummary = page.locator('#stats-cycle-trend-summary');
    await cycleSummary.scrollIntoViewIfNeeded();
    await expectElementAboveMobileTabbar(page, cycleSummary);

    // Desktop, same seeded owner: no symptoms are logged in the last completed
    // cycle, so the "Top symptoms in your last cycle" panel renders its empty
    // state in a two-column row beside the all-time symptom counts. A stretched
    // grid item once made such an empty card as tall as its neighbour — a card
    // of white with one line in it. The card is sized to its own content: it
    // shares the row's top edge and ends just under its empty-state line.
    await page.setViewportSize({ width: 1280, height: 900 });
    await page.goto('/stats');
    await expect(page).toHaveURL(/\/stats$/);
    const symptomsPanel = page.locator('[data-stats-last-cycle-symptoms]');
    const bbtPanel = page.locator('[data-stats-bbt-panel]');
    await expect(symptomsPanel.locator('.stats-empty-state')).toBeVisible();
    await expect(bbtPanel).toBeVisible();
    // The populated page is the only state that renders a section heading below
    // the factor-context h2, so the heading walk runs here too — the dedicated
    // heading test registers a fresh owner and sees the empty state. Pin the
    // nested heading itself: without it the walk would prove nothing new.
    await expect(page.locator('[data-stats-factor-recent-cycles] h3')).toBeVisible();
    await assertHeadingStructure(page, '/stats (populated)');
    const symptomsBox = await symptomsPanel.boundingBox();
    const neighbourBox = await page
      .locator('.stats-pair-grid > :not([data-stats-last-cycle-symptoms])')
      .first()
      .boundingBox();
    const emptyBox = await symptomsPanel.locator('.stats-empty-state').boundingBox();
    expect(symptomsBox, 'last-cycle symptoms panel must have a visible box').not.toBeNull();
    expect(neighbourBox, 'the symptom-count panel beside it must have a visible box').not.toBeNull();
    expect(emptyBox).not.toBeNull();
    expect(Math.round(symptomsBox!.y), 'the two symptom panels share one row').toBe(Math.round(neighbourBox!.y));
    expect(
      symptomsBox!.y + symptomsBox!.height,
      `empty-state card ${symptomsBox!.height}px must end under its own content, not stretch to the row`,
    ).toBeLessThanOrEqual(emptyBox!.y + emptyBox!.height + 48);
  });

  test('mobile tap targets meet the minimum size (tabbar 44px, language pills 40px)', async ({
    page,
  }) => {
    await page.setViewportSize({ width: 390, height: 844 });

    // The pre-auth language control is auth-free — check it before registering.
    await page.goto('/login');
    const trigger = page.locator('.lang-switch summary');
    const triggerBox = await trigger.boundingBox();
    expect(triggerBox, 'language trigger must have a visible box').not.toBeNull();
    expect(triggerBox!.height, 'language trigger must be at least 40px tall').toBeGreaterThanOrEqual(40);
    await trigger.click();
    const options = page.locator('.lang-switch .lang-link');
    const optionCount = await options.count();
    expect(optionCount).toBeGreaterThan(0);
    for (let index = 0; index < optionCount; index++) {
      const box = await options.nth(index).boundingBox();
      expect(box, `language option ${index} must have a visible box`).not.toBeNull();
      expect(box!.height, 'language option must be at least 40px tall').toBeGreaterThanOrEqual(40);
    }
    await assertNoHorizontalOverflow(page);

    // Owner bottom tabbar links must fill the visible bar (>=44px effective).
    await registerOwnerAndReachDashboard(page, 'visual-tap-target');
    await page.setViewportSize({ width: 390, height: 844 });
    await page.goto('/dashboard');
    const tabbarLinks = page.locator('nav.mobile-tabbar a');
    const linkCount = await tabbarLinks.count();
    expect(linkCount).toBeGreaterThan(0);
    for (let index = 0; index < linkCount; index++) {
      const box = await tabbarLinks.nth(index).boundingBox();
      expect(box, `tabbar link ${index} must have a visible box`).not.toBeNull();
      expect(box!.height, 'tabbar link must be at least 44px tall').toBeGreaterThanOrEqual(44);
    }
  });

  test('primary actions clear WCAG AA text contrast in both themes', async ({ page }) => {
    await page.setViewportSize({ width: 1280, height: 900 });

    // Pre-auth first: the login submit is the same `.btn-primary` component that
    // carries every owner-facing primary action, and it needs no account.
    await page.goto('/login');
    await expect(page).toHaveURL(/\/login$/);

    for (const theme of ['light', 'dark'] as const) {
      await applyTheme(page, theme);
      await expectTextContrastAA(page, '.btn-primary', `login primary action (${theme})`);

      // The hover fill is a second painted background. Both endpoints of the
      // transition must pass, so a reading taken mid-transition is bounded by
      // them and cannot go under the bar.
      await page.locator('form .btn-primary').first().hover();
      await expectTextContrastAA(
        page,
        'form .btn-primary',
        `login primary action, hovered (${theme})`
      );
    }

    // The dashboard editor carries the owner-facing primary action, on a card
    // rather than on the page canvas.
    await registerOwnerAndReachDashboard(page, 'visual-contrast');
    await page.setViewportSize({ width: 1280, height: 900 });
    await page.goto('/dashboard');
    await expect(page).toHaveURL(/\/dashboard$/);

    // With the journal on autosave there is no save button, so the dashboard's
    // primary action is the manual cycle start — and it only paints as primary
    // once today is a cycle start. Mark it, so the phase-tinted fill this test
    // exists for is actually on screen.
    await page.locator('[data-dashboard-cycle-start-button]').click();
    expect(await acceptCycleStartConfirms(page)).toBeGreaterThan(0);
    await expect(page.locator('[data-dashboard-editor] .btn-primary')).toBeVisible();

    const editor = page.locator('[data-dashboard-editor]');
    await expect(editor).toHaveAttribute('data-phase', /.+/);

    const primaryAction = page.locator('[data-dashboard-editor] .btn-primary');

    for (const theme of ['light', 'dark'] as const) {
      await applyTheme(page, theme);
      await expectTextContrastAA(
        page,
        '[data-dashboard-editor] .btn-primary',
        `dashboard primary action (${theme})`
      );

      // The primary role paints ONE fill. The editor used to re-tint its action
      // per cycle phase and per fertile window, which is how a green button
      // reached a rose/amber product; contrast alone cannot see that, because
      // every tint cleared the bar on its own. `data-phase` and `data-fertility`
      // are server-rendered, so setting them directly reaches every state
      // without seeding a cycle per state, and the next applyTheme reload
      // restores them.
      const fills = new Set<string>();
      const states: readonly { phase: string; fertility: string }[] = [
        { phase: 'menstrual', fertility: 'outside_estimated_window' },
        { phase: 'follicular', fertility: 'outside_estimated_window' },
        { phase: 'luteal', fertility: 'outside_estimated_window' },
        { phase: 'luteal', fertility: 'fertile' },
      ];
      for (const { phase, fertility } of states) {
        await editor.evaluate(
          (node, value) => {
            node.setAttribute('data-phase', value.phase);
            node.setAttribute('data-fertility', value.fertility);
          },
          { phase, fertility }
        );
        await expect(editor).toHaveAttribute('data-phase', phase);
        await expect(editor).toHaveAttribute('data-fertility', fertility);
        fills.add(
          await primaryAction.evaluate((node) => {
            const painted = getComputedStyle(node);
            return `${painted.backgroundColor} | ${painted.backgroundImage}`;
          })
        );
      }
      expect(
        [...fills],
        `primary action must paint one fill across cycle phases (${theme})`
      ).toHaveLength(1);
    }

    // The calendar day panel's edit action is the screen's primary, so it is a
    // third surface painting `--action-primary` — here over a journal card
    // rather than over the page canvas. A day needs an entry for the panel to
    // render its read view, where that action lives.
    const dayISO = shiftISODate(await todayISOFromDashboard(page), -2);
    const dayMonth = dayISO.slice(0, 7);
    const dayForm = await openCalendarDayEditor(page, dayISO);
    await dayForm.locator('input[name="is_period"]').check();
    await saveDayEditorForm(page, dayISO, dayForm);

    const dayPanelPrimary = '#day-editor [data-action-weight="primary"]';
    for (const theme of ['light', 'dark'] as const) {
      await page.goto(`/calendar?month=${dayMonth}&day=${dayISO}`);
      await applyTheme(page, theme);
      await expect(page.locator(dayPanelPrimary)).toBeVisible();
      await expectTextContrastAA(
        page,
        dayPanelPrimary,
        `calendar day panel primary action (${theme})`
      );
    }
  });

  test('owner pages expose a single h1 and never skip heading levels', async ({ page }) => {
    await registerOwnerAndReachDashboard(page, 'visual-heading-order');

    await page.goto('/dashboard');
    await expect(page).toHaveURL(/\/dashboard$/);
    await assertHeadingStructure(page, '/dashboard');

    await page.goto('/stats');
    await expect(page).toHaveURL(/\/stats$/);
    await assertHeadingStructure(page, '/stats');

    await page.goto('/settings');
    await expect(page).toHaveURL(/\/settings(#[\w-]+)?$/);
    await assertHeadingStructure(page, '/settings');

    // Calendar: open a day so the day panel heading (h2 under the page h1) renders.
    const today = await todayISOFromDashboard(page);
    await page.goto('/calendar');
    await expect(page).toHaveURL(/\/calendar/);
    await page.locator(`[data-day-editor-open="${today}"]`).first().click();
    await expect(page.locator('#day-editor h2')).toBeVisible();
    await assertHeadingStructure(page, '/calendar');
  });
});

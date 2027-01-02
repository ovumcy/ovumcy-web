import { parseISODateParts } from './support/iso-date-helpers';
import { expect, test, type Locator, type Page } from './support/fixtures';
import {
  completeOnboardingIfPresent,
  continueFromRecoveryCode,
  createCredentials,
  expectInlineRegisterRecoveryStep,
  readRecoveryCode,
  registerOwnerViaUI,
  apiOriginHeader,
} from './support/auth-helpers';
import { applyTheme } from './support/contrast-helpers';
import { saveSettingsLanguage } from './support/language-helpers';
import { expectElementAboveMobileTabbar } from './support/mobile-layout-helpers';
import { ensureNotesFieldVisible } from './support/note-helpers';
import {
  markCycleStart,
  markCycleStartViaAPI,
  openCalendarDayEditor,
  saveDayEditorForm,
  settleCalendarGridRefresh,
  watchCalendarGridRefresh,
} from './support/stats-helpers';
import { setRequestTimezoneFromBrowser } from './support/timezone-helpers';
import { checkStyledControl } from './support/form-helpers';
import { onboardingStepOneSubmit, selectOnboardingStartDate } from './support/onboarding-helpers';
import { localeText } from './support/locale-helpers';
import {
  acceptConfirmDialog,
  cancelConfirmDialog,
  expectConfirmDialogCaptions,
  mutatingRequestsDuring,
} from './support/confirm-dialog-helpers';

function shiftISODate(iso: string, days: number): string {
  const [y, m, d] = parseISODateParts(iso);
  const date = new Date(y, m - 1, d);
  date.setDate(date.getDate() + days);

  const yyyy = date.getFullYear();
  const mm = String(date.getMonth() + 1).padStart(2, '0');
  const dd = String(date.getDate()).padStart(2, '0');
  return `${yyyy}-${mm}-${dd}`;
}

async function registerOwnerOnCalendar(page: Page, prefix: string): Promise<void> {
  const creds = createCredentials(prefix);

  await registerOwnerViaUI(page, creds);
  await expectInlineRegisterRecoveryStep(page);

  await readRecoveryCode(page);
  await continueFromRecoveryCode(page);
  await completeOnboardingIfPresent(page);

  await setRequestTimezoneFromBrowser(page);
  await page.goto('/calendar');
  await expect(page).toHaveURL(/\/calendar(?:\?.*)?$/);
}

async function openCalendarNotes(form: Locator): Promise<void> {
  await ensureNotesFieldVisible(form, '#calendar-notes');
}

async function openSexActivityDisclosure(form: Locator): Promise<void> {
  const disclosure = form.locator('details[data-sex-activity-details]');
  const isOpen = await disclosure.evaluate((element) => element.hasAttribute('open'));
  if (!isOpen) {
    await disclosure.locator('summary').click();
  }
  await expect(form.locator('[data-sex-activity-option="protected"]')).toBeVisible();
}

/** The computed background-color the browser actually paints for a cell. */
async function paintedBackgroundColor(cell: Locator): Promise<string> {
  return cell.evaluate((node: Element) => window.getComputedStyle(node).backgroundColor);
}

async function todayISOFromCalendar(page: Page): Promise<string> {
  const todayButton = page.locator('button[data-day]:has(.calendar-today-pill)').first();
  await expect(todayButton).toBeVisible();
  const todayISO = await todayButton.getAttribute('data-day');
  expect(todayISO).toMatch(/^\d{4}-\d{2}-\d{2}$/);
  return todayISO!;
}

/** The browser's own current date as an ISO string (not the test runner's clock:
 * a test that pins the page clock needs the date the page itself sees). */
async function todayISOFromBrowser(page: Page): Promise<string> {
  return page.evaluate(() => {
    const now = new Date();
    const yyyy = now.getFullYear();
    const mm = String(now.getMonth() + 1).padStart(2, '0');
    const dd = String(now.getDate()).padStart(2, '0');
    return `${yyyy}-${mm}-${dd}`;
  });
}

/**
 * Registers a fresh owner and drives onboarding to a caller-chosen
 * `last_period_start`, without arming auto-period-fill (step 2 is submitted
 * as-is) — the shape two calendar specs need to anchor a prediction on a
 * specific day rather than on `completeOnboardingIfPresent`'s fixed today-3.
 *
 * The step-2 submit and the redirect to `/dashboard` are awaited together
 * (bound to the click's own navigation, not a generic network-idle wait):
 * `/dashboard` is server-rendered with no `hx-get` lazy-loads of its own, and
 * a `networkidle` wait here was measured to never resolve (probed against
 * this exact call site: 9 minutes, no settle) — some long-lived connection on
 * that page keeps the network "busy" by Playwright's definition, so
 * `networkidle` is the wrong signal for this transition, matching this
 * suite's own rule against binding waits to anything but a concrete signal.
 */
async function registerAndOnboardOnDate(page: Page, prefix: string, startISO: string): Promise<void> {
  const creds = createCredentials(prefix);
  await registerOwnerViaUI(page, creds);
  await expectInlineRegisterRecoveryStep(page);
  await readRecoveryCode(page);
  await continueFromRecoveryCode(page);

  await selectOnboardingStartDate(page, startISO);
  await onboardingStepOneSubmit(page).click();
  const stepTwoForm = page.locator('form[hx-post="/api/v1/onboarding/steps/2"]');
  await expect(stepTwoForm).toBeVisible();
  await Promise.all([
    page.waitForURL(/\/dashboard(?:\?.*)?$/, { timeout: 15000 }),
    stepTwoForm.locator('[data-onboarding-step2-submit]').click(),
  ]);
  await setRequestTimezoneFromBrowser(page);
}

test.describe('Calendar page', () => {
  test('default month renders and navigation prev/next/today works', async ({ page }) => {
    await registerOwnerOnCalendar(page, 'calendar-nav');

    // Addressed by the navigation hook, not by the button utility: the Today
    // control is compact secondary navigation, so the calendar screen's only
    // primary fill is the day panel's edit action.
    const navigationCard = page.locator('[data-calendar-page-head]');
    const monthLabel = navigationCard.locator('[data-calendar-month-label]');
    const prevLink = navigationCard.locator('a.btn-secondary[href^="/calendar?month="]').first();
    const nextLink = navigationCard.locator('a.btn-secondary[href^="/calendar?month="]').nth(1);
    const todayLink = navigationCard.locator('a[data-calendar-today]');

    const initialLabel = ((await monthLabel.textContent()) ?? '').trim();
    expect(initialLabel.length).toBeGreaterThan(0);

    // Each wait names the month the control points at. The generic
    // /calendar?month=\d{4}-\d{2} shape is satisfied by the URL the click starts
    // from once a month is selected, so it would pass without the transition.
    // The bare /calendar opens today, and stepping a month keeps that open day
    // (WEB-265); Today below drops it again.
    const prevHref = new URL((await prevLink.getAttribute('href')) ?? '', page.url());
    const prevMonth = prevHref.searchParams.get('month');
    const openDay = prevHref.searchParams.get('day');
    expect(prevMonth).toMatch(/^\d{4}-\d{2}$/);
    expect(openDay).toMatch(/^\d{4}-\d{2}-\d{2}$/);
    await prevLink.click();
    await expect(page).toHaveURL(new RegExp(`/calendar\\?month=${prevMonth}&day=${openDay}$`));
    await expect(page.locator('[data-calendar-view]')).toHaveAttribute('data-selected-date', openDay ?? '');
    const prevLabel = ((await monthLabel.textContent()) ?? '').trim();
    expect(prevLabel).not.toBe(initialLabel);
    await expect(page).toHaveTitle(`${localeText('en', 'meta.title.calendar')} | ${prevLabel}`);
    await expect(
      page.getByRole('heading', { level: 1, name: `${localeText('en', 'calendar.title')} ${prevLabel}`, exact: true })
    ).toBeVisible();

    const nextMonth = new URL((await nextLink.getAttribute('href')) ?? '', page.url()).searchParams.get('month');
    expect(nextMonth).toMatch(/^\d{4}-\d{2}$/);
    expect(nextMonth).not.toBe(prevMonth);
    await nextLink.click();
    await expect(page).toHaveURL(new RegExp(`/calendar\\?month=${nextMonth}&day=${openDay}$`));

    await todayLink.click();
    await expect(page).toHaveURL(/\/calendar$/);
    await expect(page.locator('button[data-day]:has(.calendar-today-pill)')).toHaveCount(1);
  });

  test('invalid month query renders the calendar with a notice instead of redirecting', async ({ page }) => {
    // WEB-230: the old silent 303 to /calendar left the owner guessing why
    // the link they followed opened somewhere else.
    await registerOwnerOnCalendar(page, 'calendar-invalid-month');

    await page.goto('/calendar?month=9999-99');
    await expect(page).toHaveURL(/\/calendar\?month=9999-99$/);
    // Address the page title by the key it declares. The regex this replaces
    // listed three of six languages and, being an alternation, matched any of
    // them regardless of which language the page was actually rendering.
    const title = page.locator('h1[data-title-key="calendar.title"]');
    await expect(title).toBeVisible();
    await expect(title).toContainText(localeText('en', 'calendar.title'));
    await expect(page.locator('[data-calendar-month-invalid]')).toHaveText(localeText('en', 'calendar.month_invalid'));
  });

  test('the calendar reaches an entry older than the three-year window and explains its start', async ({ page }) => {
    // WEB-230: a day the API accepts and the day panel serves must be
    // reachable on the calendar too, with ?day= kept, and the disabled Prev at
    // the earliest month says why it is disabled.
    await registerOwnerOnCalendar(page, 'calendar-history-bound');
    await markCycleStartViaAPI(page, '2015-06-10');

    await page.goto('/calendar?month=2015-06&day=2015-06-10');
    await expect(page.locator('#calendar-grid-refresh')).toHaveAttribute('hx-get', '/calendar?month=2015-06');
    await expect(page.locator('[data-calendar-view]')).toHaveAttribute('data-selected-date', '2015-06-10');
    const hint = page.locator('[data-calendar-history-limit]');
    await expect(hint).toHaveText(localeText('en', 'calendar.history_limit'));
    await expect(page.locator('[data-calendar-month-nav] [aria-describedby="calendar-history-limit"]')).toHaveCount(1);

    await page.goto('/calendar?month=2015-07');
    await expect(page.locator('[data-calendar-month-nav] a[href^="/calendar?month=2015-06"]')).toHaveCount(1);
    await expect(hint).toHaveCount(0);
  });

  test('far-future month query renders the clamped month with the next link disabled', async ({ page }) => {
    // WEB-14 SEC-H5 sibling of the invalid-month case above: "9999-12" is a
    // syntactically valid month (unlike "9999-99"), so the page renders 200
    // at the requested URL instead of redirecting — but the rendered month
    // is clamped to services.CalendarMaximumNavigableMonth (three years
    // out), never the requested far-future value, and the "next" link is
    // disabled there exactly as "prev" is at the lower bound.
    await registerOwnerOnCalendar(page, 'calendar-far-future-month');

    const navigationCard = page.locator('[data-calendar-page-head]');
    const monthLabel = navigationCard.locator('[data-calendar-month-label]');
    const initialLabel = ((await monthLabel.textContent()) ?? '').trim();

    await page.goto('/calendar?month=9999-12');
    await expect(page).toHaveURL(/\/calendar\?month=9999-12$/);

    const title = page.locator('h1[data-title-key="calendar.title"]');
    await expect(title).toBeVisible();

    const clampedLabel = ((await monthLabel.textContent()) ?? '').trim();
    expect(clampedLabel.length).toBeGreaterThan(0);
    expect(clampedLabel).not.toBe(initialLabel);

    const nextDisabled = navigationCard.locator('span.btn-disabled[aria-disabled="true"]');
    await expect(nextDisabled).toHaveCount(1);
    await expect(nextDisabled).toHaveText(localeText('en', 'calendar.next'));

    const prevLink = navigationCard.locator('a.btn-secondary[href^="/calendar?month="]');
    await expect(prevLink).toHaveCount(1);
  });

  test('legend groups the grid encoding by concept under the grid', async ({ page }) => {
    await registerOwnerOnCalendar(page, 'calendar-legend');

    const legend = page.locator('[data-calendar-legend]');
    await expect(legend).toBeVisible();
    await expect(legend.locator('.legend-swatch-today')).toHaveCount(1);
    // A fresh owner has no completed cycle, so the grid draws no fertile window,
    // start window, overlap or ovulation mark, and the legend lists none of them.
    // The legend lists concepts, not the CSS states the grid happens to have, and
    // only the ones the grid draws for this view.
    await expect(legend.locator('.legend-swatch-start-window')).toHaveCount(0);
    await expect(legend.locator('.legend-swatch-fertile')).toHaveCount(0);
    await expect(legend.locator('.legend-swatch-overlap-period-fertile')).toHaveCount(0);
    await expect(legend.locator('.calendar-ovulation-dot')).toHaveCount(0);

    // The legend closes the grid card: it sits under the last day cell inside
    // the same panel, so the key is read together with the month it explains.
    const legendBox = await legend.boundingBox();
    const lastCellBox = await page.locator('#calendar-grid-panel button[data-day]').last().boundingBox();
    const panelBox = await page.locator('#calendar-grid-panel').boundingBox();
    expect(legendBox).not.toBeNull();
    expect(lastCellBox).not.toBeNull();
    expect(panelBox).not.toBeNull();
    expect(legendBox!.y).toBeGreaterThanOrEqual(lastCellBox!.y + lastCellBox!.height);
    expect(legendBox!.y + legendBox!.height).toBeLessThanOrEqual(panelBox!.y + panelBox!.height + 1);

    // A fresh owner does not track temperature, and the dash only ever marks a
    // projection awaiting a temperature shift, so the legend must not draw it.
    await expect(legend.locator('.calendar-ovulation-dash')).toHaveCount(0);
  });

  test('the band/window overlap paints a fill neither of its two parents paints', async ({
    page,
  }) => {
    // A projected bleeding day that also falls inside the fertile window is a
    // state of its own, and the grid resolves one fill per cell — so if the
    // overlap fill ever collapses onto the predicted-period fill or the fertile
    // fill, one of the two facts silently disappears from the month, which is
    // the defect this state exists to close. The legend swatches are the
    // measurable form of that: each paints exactly the fill its cell paints,
    // from the same token. The legend lists only the states the grid draws, so
    // the owner is seeded to draw all three: three completed 21-day cycles with
    // a 10-day period put the projected band of the next cycle over its own
    // fertile window, and the month holding the middle of that overlap is shown.
    //
    // Both layers are read, not just background-color: the projected fill is a
    // gradient over no colour at all, so on background-color alone two states
    // that share nothing would compare equal.
    test.slow();
    await registerOwnerOnCalendar(page, 'calendar-overlap-fill');

    const csrf = (await page.locator('meta[name="csrf-token"]').getAttribute('content')) ?? '';
    const geometry = await page.request.patch('/api/v1/users/current/cycle', {
      headers: { ...apiOriginHeader(page), 'X-CSRF-Token': csrf, 'Content-Type': 'application/json' },
      data: {
        cycle_length: 21,
        period_length: 10,
        auto_period_fill: true,
        irregular_cycle: false,
        unpredictable_cycle: false,
        age_group: '',
        usage_goal: 'health',
      },
    });
    expect(geometry.status(), 'patch the 21/10 cycle geometry').toBeLessThan(400);

    const today = await todayISOFromBrowser(page);
    for (const offset of [-70, -49, -28, -7]) {
      await markCycleStartViaAPI(page, shiftISODate(today, offset));
    }
    // The next start is projected at today+14; ovulation on its cycle day 8
    // clamps the band to +14..+20 inside the window +16..+21, so +18 is an
    // overlap day whatever month boundary the run date puts around it.
    const overlapISO = shiftISODate(today, 18);
    await page.goto(`/calendar?month=${overlapISO.slice(0, 7)}`);
    await expect(page.locator('.calendar-cell-overlap-period-fertile').first()).toBeVisible();

    const legend = page.locator('[data-calendar-legend]');
    const swatches = {
      predicted: legend.locator('.legend-swatch-predicted'),
      fertile: legend.locator('.legend-swatch-fertile'),
      overlap: legend.locator('.legend-swatch-overlap-period-fertile'),
    } as const;
    for (const [name, swatch] of Object.entries(swatches)) {
      await expect(swatch, `${name} swatch`).toHaveCount(1);
    }

    for (const theme of ['light', 'dark'] as const) {
      await applyTheme(page, theme);

      const painted = async (swatch: Locator): Promise<string> =>
        swatch.evaluate((node: Element) => {
          const computed = window.getComputedStyle(node);
          return `${computed.backgroundColor} | ${computed.backgroundImage}`;
        });

      const predicted = await painted(swatches.predicted);
      const fertile = await painted(swatches.fertile);
      const overlap = await painted(swatches.overlap);

      expect(overlap, `${theme}: the overlap paints the projected-period fill`).not.toBe(predicted);
      expect(overlap, `${theme}: the overlap paints the fertile fill`).not.toBe(fertile);
      // The control: the two parents were already distinct, so a reading in
      // which everything differs from everything proves nothing.
      expect(predicted, `${theme}: projected-period and fertile fills collapsed`).not.toBe(fertile);
      // A fill that resolves to nothing would satisfy every inequality above.
      expect(overlap, `${theme}: the overlap cell has no fill at all`).toContain(
        'repeating-linear-gradient'
      );
    }

    // The same owner draws a projected ovulation on day 8 of the next cycle, so
    // its month is the view where the legend owes the dot, at a size the reader
    // can find and with the ring that sets it off from the fills.
    await page.goto(`/calendar?month=${shiftISODate(today, 21).slice(0, 7)}`);
    // In the cell the estimate rings the day number with the legend's dashed line.
    const ovulationNumber = page.locator('button.calendar-cell-has-ovulation .calendar-day-number').first();
    await expect(ovulationNumber).toBeVisible();
    await expect(ovulationNumber).toHaveCSS('border-top-style', 'dashed');
    const ovulationDot = legend.locator('.calendar-ovulation-dot');
    await expect(ovulationDot).toHaveCount(1);
    const dotStyles = await ovulationDot.evaluate((node) => {
      const computed = window.getComputedStyle(node);
      return {
        width: parseFloat(computed.width || '0'),
        boxShadow: computed.boxShadow || '',
      };
    });
    expect(dotStyles.width).toBeGreaterThanOrEqual(12);
    expect(dotStyles.boxShadow).not.toBe('none');
  });

  test('mobile calendar keeps the legend scrollable above the bottom tabbar', async ({ page }) => {
    await registerOwnerOnCalendar(page, 'calendar-mobile-safe-area');
    await page.setViewportSize({ width: 390, height: 844 });
    await page.reload();
    await expect(page).toHaveURL(/\/calendar(?:\?.*)?$/);

    const legend = page.locator('.calendar-legend');
    await legend.scrollIntoViewIfNeeded();
    await expectElementAboveMobileTabbar(page, legend);
  });

  // WEB-231 / WEB-265: an unbroken note used to stretch the 375px page to one
  // weekday per screen, and the today pill was hidden on every phone.
  test('a phone calendar stays viewport-wide with a long unbroken note and keeps a today marker', async ({ page }) => {
    await registerOwnerOnCalendar(page, 'calendar-mobile-long-note');
    await page.setViewportSize({ width: 375, height: 812 });

    const todayISO = await todayISOFromCalendar(page);
    const note = `https://example.test/${'x'.repeat(300)}`;
    const dayEditorForm = await openCalendarDayEditor(page, todayISO);
    await openCalendarNotes(dayEditorForm);
    await dayEditorForm.locator('#calendar-notes').fill(note);
    await saveDayEditorForm(page, todayISO, dayEditorForm);

    await page.goto(`/calendar?month=${todayISO.slice(0, 7)}&day=${todayISO}`);
    await expect(page.locator('#day-editor')).toContainText(note);
    const widths = await page.evaluate(() => ({
      scroll: document.documentElement.scrollWidth,
      viewport: document.documentElement.clientWidth,
    }));
    expect(widths.scroll).toBeLessThanOrEqual(widths.viewport);

    // Today is drawn as a 2px accent ring around the cell and an accent number.
    const todayCell = page.locator(`button[data-day="${todayISO}"]`);
    await expect(todayCell).toHaveAttribute('aria-current', 'date');
    await expect(todayCell).toHaveCSS('box-shadow', /0px 0px 0px 2px inset/);
    await expect(todayCell.locator('.calendar-day-number')).toHaveCSS('font-weight', '700');
  });

  test('past day entry can be edited from calendar and persists after reload', async ({ page }) => {
    await registerOwnerOnCalendar(page, 'calendar-past-edit');

    const todayISO = await todayISOFromCalendar(page);
    const pastISO = shiftISODate(todayISO, -2);
    const pastMonth = pastISO.slice(0, 7);

    const dayEditorForm = await openCalendarDayEditor(page, pastISO);

    await dayEditorForm.locator('input[name="is_period"]').check();
    await checkStyledControl(dayEditorForm.locator('input[name="flow"][value="medium"]'));

    const noteText = `calendar-note-${Date.now()}`;
    await openCalendarNotes(dayEditorForm);
    await dayEditorForm.locator('#calendar-notes').fill(noteText);
    await saveDayEditorForm(page, pastISO, dayEditorForm);

    await page.goto(`/calendar?month=${pastMonth}&day=${pastISO}`);
    await expect(page).toHaveURL(new RegExp(`/calendar\\?month=${pastMonth}&day=${pastISO}`));
    await expect(page.locator('#day-editor')).toContainText(noteText);

    const editButton = page.locator(`[data-day-editor-open="${pastISO}"]`).first();
    await expect(editButton).toBeVisible();
    await editButton.click();
    await expect(page.locator(`[data-day-editor-form][data-day-editor-date="${pastISO}"] #calendar-notes`)).toHaveValue(noteText);
    await expect(page.locator(`[data-day-editor-form][data-day-editor-date="${pastISO}"] input[name="is_period"]`)).toBeChecked();
  });

  test('logged day renders data and sex markers in the calendar grid', async ({ page }) => {
    await registerOwnerOnCalendar(page, 'calendar-markers');

    const todayISO = await todayISOFromCalendar(page);
    const pastISO = shiftISODate(todayISO, -1);
    const pastMonth = pastISO.slice(0, 7);

    const dayEditorForm = await openCalendarDayEditor(page, pastISO);
    await openSexActivityDisclosure(dayEditorForm);
    await dayEditorForm.locator('[data-sex-activity-option="protected"]').click();
    await openCalendarNotes(dayEditorForm);
    await dayEditorForm.locator('#calendar-notes').fill(`calendar-marker-${Date.now()}`);
    await saveDayEditorForm(page, pastISO, dayEditorForm);

    await page.goto(`/calendar?month=${pastMonth}&day=${pastISO}`);
    const dayButton = page.locator(`button[data-day="${pastISO}"]`);
    await expect(dayButton).toHaveAttribute('data-calendar-has-data', 'true');
    await expect(dayButton.locator('.calendar-data-marker')).toBeVisible();
    await expect(dayButton.locator('.calendar-sex-marker')).toBeVisible();
  });

  test('existing day entry can be deleted from calendar after confirmation', async ({ page }) => {
    await registerOwnerOnCalendar(page, 'calendar-delete-entry');

    const todayISO = await todayISOFromCalendar(page);
    const pastISO = shiftISODate(todayISO, -2);
    const pastMonth = pastISO.slice(0, 7);
    const noteText = `calendar-delete-${Date.now()}`;

    const dayEditorForm = await openCalendarDayEditor(page, pastISO);
    await dayEditorForm.locator('input[name="is_period"]').check();
    await openCalendarNotes(dayEditorForm);
    await dayEditorForm.locator('#calendar-notes').fill(noteText);
    await saveDayEditorForm(page, pastISO, dayEditorForm);

    await page.goto(`/calendar?month=${pastMonth}&day=${pastISO}`);
    await expect(page.locator('#day-editor')).toContainText(noteText);

    await page.locator(`[data-day-editor-open="${pastISO}"]`).first().click();
    const deleteButton = page.locator(`[data-day-delete-form][data-day-delete-date="${pastISO}"] [data-day-delete-button]`);
    await expect(deleteButton).toBeVisible();
    await deleteButton.click();

    await expect(page.locator('#confirm-modal')).toBeVisible();
    await page.locator('#confirm-modal-accept').click();

    await expect(page.locator(`[data-day-editor-form][data-day-editor-date="${pastISO}"]`)).toHaveCount(0);
    await expect(page.locator(`[data-day-editor-open="${pastISO}"]`).first()).toBeVisible();
    await expect(page.locator('#day-editor')).not.toContainText(noteText);
  });

  // Cancelling the confirmation must be inert. This is a real regression, not a
  // hypothetical: while the delete control carried `data-confirm`, htmx issued
  // the DELETE from its own listener on the form before the document-level
  // interceptor ever ran, so the dialog was decorative and Cancel erased the
  // day anyway — irrecoverable, since health data has no undo. The control now
  // uses `hx-confirm`, which htmx gates on. The template-level guard against the
  // whole class is TestNoTemplateElementMixesHTMXRequestWithDataConfirm; the
  // sibling cancel-is-inert tests cover the other gated surfaces in
  // settings-calendar-feed.spec.ts and settings-webhook.spec.ts.
  test('cancelling the delete confirmation leaves the day entry intact', async ({ page }) => {
    await registerOwnerOnCalendar(page, 'calendar-delete-cancel');

    const todayISO = await todayISOFromCalendar(page);
    const pastISO = shiftISODate(todayISO, -2);
    const pastMonth = pastISO.slice(0, 7);
    const noteText = `calendar-delete-cancel-${Date.now()}`;

    const dayEditorForm = await openCalendarDayEditor(page, pastISO);
    await dayEditorForm.locator('input[name="is_period"]').check();
    await openCalendarNotes(dayEditorForm);
    await dayEditorForm.locator('#calendar-notes').fill(noteText);
    // Bind the wait to this click's own PATCH and let the htmx cascade it triggers
    // settle, so the entry is committed — not merely submitted — before the
    // delete flow starts (same reasoning as saveDayEditorForm in
    // calendar-autofill-clear.spec.ts).
    const gridRefresh = await watchCalendarGridRefresh(page);
    const [saveRequest] = await Promise.all([
      page.waitForRequest(
        (candidate) =>
          candidate.method() === 'PATCH' && candidate.url().includes(`/api/v1/days/${pastISO}`)
      ),
      dayEditorForm.locator('button[data-save-button]').click(),
    ]);
    const saveResponse = await saveRequest.response();
    expect(saveResponse, `expected a response for PATCH /api/v1/days/${pastISO}`).not.toBeNull();
    expect(
      saveResponse!.ok(),
      `PATCH /api/v1/days/${pastISO} failed with ${saveResponse!.status()}`
    ).toBeTruthy();
    await settleCalendarGridRefresh(page, gridRefresh);

    const deleteForm = page.locator(`[data-day-delete-form][data-day-delete-date="${pastISO}"]`);
    const isDayMutation = (pathname: string) => pathname.endsWith(`/api/v1/days/${pastISO}`);

    const cancelledRequests = await mutatingRequestsDuring(page, isDayMutation, async () => {
      await openCalendarDayEditor(page, pastISO);
      const deleteButton = deleteForm.locator('[data-day-delete-button]');
      await expect(deleteButton).toBeVisible();
      await deleteButton.click();

      // The dialog must show the captions this surface declared, not a
      // hardcoded fallback: backend coverage only pins that they are declared.
      await expectConfirmDialogCaptions(page, deleteForm);
      await cancelConfirmDialog(page);

      // A reload is the concrete signal that any request the click was going to
      // issue has had its chance — no arbitrary timeout involved.
      await page.reload();
      await expect(page).toHaveURL(new RegExp(`/calendar\\?month=${pastMonth}&day=${pastISO}`));
    });
    expect(cancelledRequests, 'cancelling the delete must issue no request').toEqual([]);

    // The entry survived the dialog and the reload — asserted on the server-rendered
    // grid marker as well as the panel, so this cannot pass on stale client state.
    await expect(page.locator('#day-editor')).toContainText(noteText);
    await expect(page.locator(`button[data-day="${pastISO}"]`)).toHaveAttribute(
      'data-calendar-has-data',
      'true'
    );

    // Positive anchor: the same control, accepted, really does delete — so the
    // assertions above prove Cancel is inert, not that the control is dead.
    await openCalendarDayEditor(page, pastISO);
    await deleteForm.locator('[data-day-delete-button]').click();
    await acceptConfirmDialog(page);

    await expect(deleteForm).toHaveCount(0);
    await expect(page.locator('#day-editor')).not.toContainText(noteText);
  });

  test('future empty day opens editor directly and keeps future warning context', async ({ page }) => {
    await registerOwnerOnCalendar(page, 'calendar-future-day');

    const todayISO = await todayISOFromCalendar(page);
    const futureISO = shiftISODate(todayISO, 3);
    const futureMonth = futureISO.slice(0, 7);

    await page.goto(`/calendar?month=${futureMonth}`);
    await expect(page).toHaveURL(new RegExp(`/calendar\\?month=${futureMonth}`));

    await page.locator(`button[data-day="${futureISO}"]`).click();

    const warningPanel = page.locator('#day-editor .card-quiet.text-sm').first();
    await expect(warningPanel).toBeVisible();
    await expect(warningPanel).not.toHaveText(/^$/);
    await expect(page.locator(`[data-day-editor-form][data-day-editor-date="${futureISO}"]`)).toBeVisible();
    await expect(page.locator(`[data-day-editor-open="${futureISO}"]`)).toHaveCount(0);
  });

  test('saved language keeps selected month/day query localized after returning from settings', async ({ page }) => {
    await registerOwnerOnCalendar(page, 'calendar-lang-query');

    const todayISO = await todayISOFromCalendar(page);
    const pastISO = shiftISODate(todayISO, -2);
    const pastMonth = pastISO.slice(0, 7);

    await page.goto(`/calendar?month=${pastMonth}&day=${pastISO}`);
    await expect(page.locator(`[data-day-editor-open="${pastISO}"]`)).toBeVisible();

    await page.goto('/settings');
    await saveSettingsLanguage(page, 'ru');

    await page.goto(`/calendar?month=${pastMonth}&day=${pastISO}`);
    await expect(page.locator('html')).toHaveAttribute('lang', 'ru');

    const currentURL = new URL(page.url());
    expect(currentURL.pathname).toBe('/calendar');
    expect(currentURL.searchParams.get('month')).toBe(pastMonth);
    expect(currentURL.searchParams.get('day')).toBe(pastISO);
    await expect(page.locator(`[data-day-editor-open="${pastISO}"]`)).toBeVisible();
  });

  test('manual cycle start button in calendar creates a period entry for that day', async ({ page }) => {
    await registerOwnerOnCalendar(page, 'calendar-manual-cycle-start');

    const todayISO = await todayISOFromCalendar(page);
    const pastISO = shiftISODate(todayISO, -3);
    const pastMonth = pastISO.slice(0, 7);

    await page.goto(`/calendar?month=${pastMonth}&day=${pastISO}`);
    await expect(page).toHaveURL(new RegExp(`/calendar\\?month=${pastMonth}&day=${pastISO}`));

    const manualStartButton = page.locator(`[data-day-cycle-start-form][data-day-cycle-start-date="${pastISO}"] [data-day-cycle-start-button]`);
    await expect(manualStartButton).toBeVisible();
    const [req] = await Promise.all([
      page.waitForRequest((candidate) => {
        return (
          candidate.method() === 'POST' &&
          candidate.url().includes(`/api/v1/days/${pastISO}/cycle-start?source=calendar`)
        );
      }),
      manualStartButton.click(),
    ]);
    const cycleStartResponse = await req.response();
    expect(cycleStartResponse, `expected a response for POST /api/v1/days/${pastISO}/cycle-start`).not.toBeNull();
    expect(
      cycleStartResponse!.ok(),
      `POST /api/v1/days/${pastISO}/cycle-start failed with ${cycleStartResponse!.status()}`
    ).toBeTruthy();

    const editButton = page.locator(`[data-day-editor-open="${pastISO}"]`).first();
    await expect(editButton).toBeVisible();
    await editButton.click();

    const dayEditorForm = page.locator(`[data-day-editor-form][data-day-editor-date="${pastISO}"]`);
    await expect(dayEditorForm).toBeVisible();
    await expect(dayEditorForm.locator('input[name="is_period"]')).toBeChecked();
  });

  test('tomorrow next to the stored start asks for the mark on the day', async ({ page }) => {
    await registerOwnerOnCalendar(page, 'calendar-future-cycle-start');

    const todayISO = await todayISOFromCalendar(page);
    const tomorrowISO = shiftISODate(todayISO, 1);
    const month = tomorrowISO.slice(0, 7);

    await page.goto(`/calendar?month=${month}&day=${tomorrowISO}`);
    await expect(page).toHaveURL(new RegExp(`/calendar\\?month=${month}&day=${tomorrowISO}`));

    // The onboarding start (today-3) is a logged cycle start in the same
    // period, and a future day may not replace it: the editor offers no
    // cycle-start form, only the notice asking for the mark on the day.
    const onTheDay = page.locator('#day-editor [data-cycle-start-on-the-day]');
    await expect(onTheDay.first()).toBeVisible();
    await expect(onTheDay.first()).toHaveText(localeText('en', 'cycle start mark on the day'));
    await expect(page.locator(`[data-day-cycle-start-form][data-day-cycle-start-date="${tomorrowISO}"]`)).toHaveCount(0);
    // The future-prediction notice would contradict the refusal, so it stays
    // off here; dashboard-warnings.spec.ts pins it where a future mark is open.
    await expect(page.locator('#day-editor [data-future-cycle-start-notice]')).toHaveCount(0);
  });

  test('summary-view manual cycle start exposes its policy node so the confirm modal opens', async ({
    page,
  }) => {
    // Regression for the calendar summary-view placement bug: the confirm script
    // resolves the policy node via form.parentElement.querySelector(
    // '[data-cycle-start-policy]'), so the hidden policy node MUST be a sibling of
    // the cycle-start form inside the same wrapper. When it was placed outside the
    // wrapper the lookup returned null, the short-gap confirm modal never opened,
    // and the POST failed with a silent 400.
    // Onboarded at today-3 without auto-period-fill, so today is an empty,
    // non-future day 3 days after the stored start: the {{else}} no-entry
    // branch, and still the replace + short-gap chain.
    const dayISO = await todayISOFromBrowser(page);
    await registerAndOnboardOnDate(page, 'calendar-cycle-start-policy-scope', shiftISODate(dayISO, -3));
    const month = dayISO.slice(0, 7);

    await page.goto(`/calendar?month=${month}&day=${dayISO}`);
    await expect(page).toHaveURL(new RegExp(`/calendar\\?month=${month}&day=${dayISO}`));
    // Pin the branch: only the no-entry view offers "Add entry".
    await expect(page.locator('#day-editor')).toContainText(localeText('en', 'calendar.no_entry'));
    await expect(page.locator(`#day-editor [data-day-editor-open="${dayISO}"]`)).toHaveText(
      localeText('en', 'calendar.add_entry')
    );

    const manualStartForm = page.locator(`[data-day-cycle-start-form][data-day-cycle-start-date="${dayISO}"]`);
    await expect(manualStartForm).toBeVisible();

    // Structural guard: the policy node must be reachable from the form's parent,
    // exactly as the confirm script looks it up. This fails immediately if the
    // template ever moves the policy node back outside the form's wrapper.
    const policyReachableFromForm = await manualStartForm.evaluate((form) =>
      Boolean(form.parentElement && form.parentElement.querySelector('[data-cycle-start-policy]')),
    );
    expect(policyReachableFromForm).toBe(true);

    // End-to-end: clicking opens the confirm modal, and accepting completes the
    // short-gap cycle start (HTTP < 400) instead of the silent 400.
    await manualStartForm.locator('[data-day-cycle-start-button]').click();
    await expect(page.locator('#confirm-modal')).toBeVisible();
    // The onboarding start is a logged cycle start, so marking today first
    // asks to replace it, then warns about the short gap.
    await expect(page.locator('#confirm-modal')).toContainText('already marked a cycle start');
    await page.locator('#confirm-modal-accept').click();
    await expect(page.locator('#confirm-modal')).toContainText('days have passed since the previous cycle');

    const [cycleStartRequest] = await Promise.all([
      page.waitForRequest((candidate) => {
        return (
          candidate.method() === 'POST' &&
          candidate.url().includes(`/api/v1/days/${dayISO}/cycle-start?source=calendar`)
        );
      }),
      page.locator('#confirm-modal-accept').click(),
    ]);
    const cycleStartResponse = await cycleStartRequest.response();
    expect(
      cycleStartResponse,
      `expected a response for POST /api/v1/days/${dayISO}/cycle-start?source=calendar`
    ).not.toBeNull();
    expect(cycleStartResponse!.status()).toBeLessThan(400);
  });

  test('BBT tracking without a confirmed signal demotes the predicted ovulation day to a tentative dash', async ({
    page,
  }) => {
    // appendCurrentCycleBBTSignal demotes the predicted OvulationDate from
    // .calendar-ovulation-dot to .calendar-ovulation-dash when:
    //   - user.TrackBBT is true
    //   - stats has a non-zero OvulationDate / NextPeriodStart
    //   - inferBBTOvulationDate finds no confirmed BBT signal in the cycle
    // Onboard 13 days back so the predicted ovulation (cycleStart + 13d)
    // lands on today. The calendar renders the current month, and its grid
    // always contains today by construction, so the demoted dash is visible
    // on every run date. (A past ovulation date can fall before the grid's
    // leading edge during the first week of a month, and a future one can
    // fall past the trailing edge at a month's end — today is the only
    // anchor that is in-grid regardless of when the test runs.) Enable
    // TrackBBT through the tracking endpoint without logging any BBT, then
    // assert the demoted day carries a tentative dash and no confirmed dot.
    // Custom onboarding flow: anchor last_period_start at today-13 so the
    // predicted ovulation (cycle day 14) lands on today, keeping the demoted
    // dash inside the current month's grid on any run date.
    const startISO = shiftISODate(await todayISOFromBrowser(page), -13);
    await registerAndOnboardOnDate(page, 'calendar-anovulatory-dash', startISO);

    // The demotion acts on the PREDICTED ovulation day, and that projection is
    // withheld until three cycles have been observed. Log this cycle's start and
    // the three before it, each exactly 28 days from the next — the length the
    // account settings already carry — so the observed cycles change nothing
    // about where the predicted ovulation lands, and the latest logged start is
    // still today-13.
    for (const cyclesBack of [3, 2, 1]) {
      await markCycleStart(page, shiftISODate(startISO, -28 * cyclesBack));
    }
    await markCycleStart(page, startISO);

    // Enable TrackBBT via the tracking settings endpoint. Send the full
    // default snapshot — the JSON body parser does not treat missing fields
    // as no-op, so a single-field patch would wipe the other tracking flags.
    // The JSON body keeps the published v1 keys, which spell the three section
    // flags in their stored, inverted form; only the settings form posts the
    // positive show_* fields the toggles are labelled with.
    const csrf = (await page.locator('meta[name="csrf-token"]').getAttribute('content')) ?? '';
    const trackingResponse = await page.request.patch('/api/v1/users/current/tracking', {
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
    expect(trackingResponse.status()).toBeLessThan(400);

    await page.goto('/calendar');
    await expect(page).toHaveURL(/\/calendar(?:\?.*)?$/);

    // The current cycle's predicted ovulation is demoted from a confirmed dot
    // to a tentative dash. We deliberately do NOT assert zero ovulation dots
    // across the whole grid: future predicted cycles legitimately paint a
    // confirmed dot, and whether one lands inside the visible month depends on
    // today's date (the next cycle's ovulation can fall in this month or the
    // next). Assert the demotion precisely instead — the demoted day cell
    // carries a dash and not a dot. tentativeOvulationMap is only ever populated
    // by this BBT demotion, so the dashed cell is exactly that day. The legend
    // keeps its own dot+dash icons inside .legend-item, excluded by data-day.
    const demotedDay = page.locator('button[data-day]:has(.calendar-ovulation-dash)');
    await expect(demotedDay.first()).toBeVisible();
    await expect(demotedDay.first().locator('.calendar-ovulation-dot')).toHaveCount(0);
  });

  test('usage_goal setting flips the calendar root data-usage-goal attribute', async ({ page }) => {
    // The tailwind palette keys fertile-edge / fertile-peak cell colors off
    // [data-calendar-view][data-usage-goal="..."]. The template wires the
    // user's UsageGoal into that attribute on every calendar render. Lock in
    // that contract: the bare wire from setting -> DOM attribute, which the
    // CSS palette on its own cannot verify.
    await registerOwnerOnCalendar(page, 'calendar-goal-palette');

    const calendarRoot = page.locator('[data-calendar-view]');
    await expect(calendarRoot).toHaveAttribute('data-usage-goal', 'health');

    const csrf = (await page.locator('meta[name="csrf-token"]').getAttribute('content')) ?? '';

    async function patchUsageGoal(goal: string): Promise<void> {
      // A body carrying the goal and nothing else takes the dashboard quick
      // switch's one-column path. This spec wants the ordinary partial save, so
      // it sends the geometry alongside the goal; every member it omits would
      // keep its stored value either way.
      const response = await page.request.patch('/api/v1/users/current/cycle', {
        headers: { ...apiOriginHeader(page), 'X-CSRF-Token': csrf, 'Content-Type': 'application/json' },
        data: {
          cycle_length: 28,
          period_length: 5,
          auto_period_fill: true,
          irregular_cycle: false,
          unpredictable_cycle: false,
          age_group: '',
          usage_goal: goal,
        },
      });
      expect(response.status(), `patch usage_goal=${goal}`).toBeLessThan(400);
    }

    await patchUsageGoal('avoid_pregnancy');
    await page.goto('/calendar');
    await expect(page.locator('[data-calendar-view]')).toHaveAttribute('data-usage-goal', 'avoid_pregnancy');

    await patchUsageGoal('trying_to_conceive');
    await page.goto('/calendar');
    await expect(page.locator('[data-calendar-view]')).toHaveAttribute('data-usage-goal', 'trying_to_conceive');
  });

  test('the two fertile tiers paint distinct fills for the default usage goal', async ({ page }) => {
    test.slow();

    // The tier classes (.calendar-cell-fertile-edge / -peak) always ship
    // alongside .calendar-cell-fertile, whose `background` SHORTHAND resets the
    // `background-color` they set. While the tier rules were written on the bare
    // class the two tied at equal specificity and the shorthand won wherever it
    // was emitted later — so the tiers rendered only under the two goal
    // selectors, and the default goal painted the whole window flat. The tier
    // rules are compounded with the base class now; this pins the RESULT, which
    // is the only form the tie cannot pass green.
    // Anchor the cycle at day 1 of the current month: on the 28/14 defaults the
    // predicted ovulation is cycle day 14 and the fertile window is the five
    // days before it, so the whole window (edge days 9-11, peak days 12-13,
    // ovulation on the 14th) sits mid-month and is inside that month's grid on
    // every run date — unlike a window anchored relative to today, which can
    // fall past the grid's trailing edge at a month's end.
    // On the 29th-31st day 1 would put the running cycle past its 28-day
    // reference, where the fertile window is withheld on every surface, so the
    // anchor moves up to keep today on cycle day 28 at most; it is then the 4th
    // at the latest, and the window still ends by the 17th.
    const todayISO = await todayISOFromBrowser(page);
    const monthISO = todayISO.slice(0, 7);
    const anchorDay = Math.max(1, Number(todayISO.slice(8, 10)) - 27);
    const anchorISO = `${monthISO}-${String(anchorDay).padStart(2, '0')}`;
    await registerAndOnboardOnDate(page, 'calendar-fertile-tiers', anchorISO);

    // The fertile window is withheld until three cycles have been observed, so
    // the three cycles before this one are logged as well, 28 days apart — the
    // length the account settings already carry, so the window stays mid-month
    // exactly as described above. Three of them, none counted from the anchor:
    // on a run date that IS the 1st, the anchor itself has not closed a cycle yet,
    // and the three before it have.
    await markCycleStart(page, shiftISODate(anchorISO, -84));
    await markCycleStart(page, shiftISODate(anchorISO, -56));
    await markCycleStart(page, shiftISODate(anchorISO, -28));
    await markCycleStart(page, anchorISO);

    await page.goto(`/calendar?month=${monthISO}`);
    await expect(page.locator('[data-calendar-view]')).toHaveAttribute('data-usage-goal', 'health');

    // The ovulation day carries .calendar-cell-fertile on its own — that is the
    // flat fill the two tiers have to differ from.
    const flatCell = page.locator(
      '.calendar-cell-fertile:not(.calendar-cell-fertile-edge):not(.calendar-cell-fertile-peak)'
    );
    const edgeCell = page.locator('.calendar-cell-fertile-edge');
    const peakCell = page.locator('.calendar-cell-fertile-peak');
    await expect(flatCell.first()).toBeVisible();
    await expect(edgeCell.first()).toBeVisible();
    await expect(peakCell.first()).toBeVisible();

    for (const theme of ['light', 'dark'] as const) {
      await applyTheme(page, theme);

      const flat = await paintedBackgroundColor(flatCell.first());
      const edge = await paintedBackgroundColor(edgeCell.first());
      const peak = await paintedBackgroundColor(peakCell.first());

      expect(edge, `${theme}: fertile edge paints the flat fertile fill`).not.toBe(flat);
      expect(peak, `${theme}: fertile peak paints the flat fertile fill`).not.toBe(flat);
      expect(peak, `${theme}: fertile peak paints the fertile edge fill`).not.toBe(edge);

      // The contrast gate resolves rgb()/rgba() only; a fill that computes to
      // any other form (color-mix() serialises as color(srgb ...)) is one it
      // cannot flatten, so it would be unmeasurable rather than compliant.
      for (const [label, value] of [
        ['fertile edge', edge],
        ['fertile peak', peak],
      ] as const) {
        expect(value, `${theme}: ${label} fill is not resolvable as rgb()/rgba()`).toMatch(
          /^rgba?\(/
        );
      }
    }
  });

  test('summary-view manual cycle start on a day WITH logged data exposes its policy node so the confirm modal opens', async ({
    page,
  }) => {
    // Companion to the no-data summary regression above. #238 moved the hidden
    // [data-cycle-start-policy] node inside the cycle-start form's wrapper in
    // BOTH calendar summary-view branches of day_editor_partial.html, but its
    // regression only exercises the {{else}} "no entry" branch (a fresh day with
    // HasDayData false). This closes the gap on the {{if .HasDayData}} branch:
    // a day that HAS a logged entry must still render the manual cycle-start
    // form and its policy node as siblings inside the same wrapper, so the
    // confirm script's form.parentElement.querySelector('[data-cycle-start-policy]')
    // resolves and the short-gap modal opens instead of the POST silently 400ing.
    await registerOwnerOnCalendar(page, 'calendar-cycle-start-policy-withdata');

    const todayISO = await todayISOFromCalendar(page);
    const dayISO = todayISO;
    const month = dayISO.slice(0, 7);

    // Give today a non-cycle-start entry (a note) so its summary
    // view renders the with-data branch. The onboarding anchor stays
    // last_period_start = today-3, so today is a 3-day short gap and
    // manual cycle start stays allowed. Saving the note through the normal day
    // editor writes it on today's cell regardless of the runner timezone.
    const noteText = `calendar-withdata-${Date.now()}`;
    const dayEditorForm = await openCalendarDayEditor(page, dayISO);
    await openCalendarNotes(dayEditorForm);
    await dayEditorForm.locator('#calendar-notes').fill(noteText);
    const [saveRequest] = await Promise.all([
      page.waitForRequest(
        (candidate) =>
          candidate.method() === 'PATCH' && candidate.url().includes(`/api/v1/days/${dayISO}`),
      ),
      dayEditorForm.locator('button[data-save-button]').click(),
    ]);
    const saveResponse = await saveRequest.response();
    expect(saveResponse, `expected a response for PATCH /api/v1/days/${dayISO}`).not.toBeNull();
    expect(
      saveResponse!.ok(),
      `PATCH /api/v1/days/${dayISO} failed with ${saveResponse!.status()}`
    ).toBeTruthy();

    // Reload the summary (non-edit) view for today. It now renders the
    // with-data branch: the logged note is shown by owner_log_summary, which the
    // "no entry" branch never renders — proof we are on the {{if .HasDayData}}
    // path — and the "edit entry" affordance sits next to the cycle-start form.
    await page.goto(`/calendar?month=${month}&day=${dayISO}`);
    await expect(page).toHaveURL(new RegExp(`/calendar\\?month=${month}&day=${dayISO}`));
    await expect(page.locator('#day-editor')).toContainText(noteText);
    await expect(page.locator(`[data-day-editor-open="${dayISO}"]`).first()).toBeVisible();

    const manualStartForm = page.locator(`[data-day-cycle-start-form][data-day-cycle-start-date="${dayISO}"]`);
    await expect(manualStartForm).toBeVisible();

    // Structural guard, identical to the no-data regression: the policy node
    // must be reachable from the form's parent, exactly as the confirm script
    // looks it up. This fails immediately if the template ever moves the policy
    // node back outside the with-data branch's cycle-start wrapper.
    const policyReachableFromForm = await manualStartForm.evaluate((form) =>
      Boolean(form.parentElement && form.parentElement.querySelector('[data-cycle-start-policy]')),
    );
    expect(policyReachableFromForm).toBe(true);

    // End-to-end: clicking opens the confirm modal, and accepting completes the
    // short-gap cycle start (HTTP < 400) instead of the silent 400.
    await manualStartForm.locator('[data-day-cycle-start-button]').click();
    await expect(page.locator('#confirm-modal')).toBeVisible();
    // The onboarding start is a logged cycle start, so marking today first
    // asks to replace it, then warns about the short gap.
    await expect(page.locator('#confirm-modal')).toContainText('already marked a cycle start');
    await page.locator('#confirm-modal-accept').click();
    await expect(page.locator('#confirm-modal')).toContainText('days have passed since the previous cycle');

    const [cycleStartRequest] = await Promise.all([
      page.waitForRequest((candidate) => {
        return (
          candidate.method() === 'POST' &&
          candidate.url().includes(`/api/v1/days/${dayISO}/cycle-start?source=calendar`)
        );
      }),
      page.locator('#confirm-modal-accept').click(),
    ]);
    const cycleStartResponse = await cycleStartRequest.response();
    expect(
      cycleStartResponse,
      `expected a response for POST /api/v1/days/${dayISO}/cycle-start?source=calendar`
    ).not.toBeNull();
    expect(cycleStartResponse!.status()).toBeLessThan(400);
  });
});

// The key closes the month card, so at the two reference sizes it has to be on
// screen with the month before any scroll: on a phone above the tab bar, on a
// desktop inside the viewport.
for (const size of [
  { name: 'phone', width: 390, height: 844, tabbar: true },
  { name: 'desktop', width: 1360, height: 900, tabbar: false },
] as const) {
  test(`the calendar legend is on screen with the month on ${size.name} (${size.width}x${size.height})`, async ({ page }) => {
    await page.setViewportSize({ width: size.width, height: size.height });
    await registerOwnerOnCalendar(page, `calendar-legend-fold-${size.name}`);
    await page.evaluate(() => window.scrollTo(0, 0));

    const legend = page.locator('[data-calendar-legend]');
    await expect(legend).toBeVisible();
    const legendBox = await legend.boundingBox();
    expect(legendBox).not.toBeNull();

    let floor: number = size.height;
    const tabbar = page.locator('nav.mobile-tabbar');
    if (size.tabbar) {
      // A phone must show the tab bar: a missing one would drop the floor and
      // let the legend pass under a bar that is not there.
      await expect(tabbar).toBeVisible();
      const tabbarBox = await tabbar.boundingBox();
      expect(tabbarBox, 'the tab bar has a layout box').not.toBeNull();
      floor = Math.min(floor, tabbarBox!.y);
    } else {
      await expect(tabbar).toBeHidden();
    }
    expect(legendBox!.y + legendBox!.height, 'the legend ends above the fold').toBeLessThanOrEqual(floor);
  });
}

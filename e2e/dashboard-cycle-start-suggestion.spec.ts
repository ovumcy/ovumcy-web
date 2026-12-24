import { test, expect, type Page } from './support/fixtures';
import { apiOriginHeader } from './support/auth-helpers';
import {
  acceptCycleStartConfirms,
  cancelConfirmDialog,
  mutatingRequestsDuring,
} from './support/confirm-dialog-helpers';
import { localeText } from './support/locale-helpers';
import {
  expectNoHtmxRequestInFlight,
  registerAndOnboardWithStartDaysAgo,
  shiftISODate,
  todayISOFromDashboard,
} from './support/stats-helpers';

/**
 * The dashboard's calm cycle-start SUGGESTION — the `[data-cycle-start-suggestion]`
 * hint inside `#dashboard-cycle-start` — as opposed to the inline cycle-start
 * QUESTION beside the period toggle, which `dashboard_journal_regressions_test.go`
 * and the day-editor specs already cover.
 *
 * Reaching it is not just "a period day after a long gap". The dashboard renders
 * the hint under `ShowCycleStartSuggestion && !ShowCycleStartQuestion`
 * (`dashboard.html`), and both flags share one core in
 * `internal/services/cycle_start_policy.go`:
 *
 *   ShowCycleStartSuggestion = today is a period day, is not already a cycle
 *                              start, and sits >= 15 days (manualCycleStart
 *                              SuggestionGapDays) past the latest anchor —
 *                              latest explicit `cycle_start` log, else the
 *                              account's last-period-start.
 *   ShowCycleStartQuestion   = the same core AND no competing cycle start
 *                              inside today's period cluster.
 *
 * So the suggestion state is exactly the core plus a competing cycle start in
 * the cluster: bleeding that already carries this cycle's recorded start.
 * `ShouldAskCycleStartQuestion`'s own comment names why the inline one-tap
 * question steps aside there — answering yes would have to REPLACE that start,
 * which belongs to the manual control's confirmation flow — and the calm hint
 * is what points at that control.
 *
 * Seeded state (offsets from the server's today, read off the dashboard):
 *
 *   -40  onboarding start, so the account's last-period-start cannot become the
 *        anchor (the default onboarding of today-3 would make the gap 3 and no
 *        hint would render at all)
 *   -16  explicit cycle start -> the anchor, gap 16 >= 15, the FIRST day of the
 *        period cluster below, and the competing start inside it
 *   -12, -8, -4, today  period days at <= 5-day steps, which is what keeps them
 *        in ONE period cluster: `buildPeriodClusters` splits only on a gap of
 *        5+ empty days, so -16..today stays a single cluster and -16's start
 *        competes with today
 *
 * Auto-period-fill (on by default from onboarding) widens each written day
 * forward by up to the period length and never writes a cycle start, so it can
 * only reinforce that single cluster, never split it or move the anchor.
 *
 * Why the competing start sits on the cluster's FIRST day: that position is the
 * one the flow used to lose, so it is where the browser lane is worth spending.
 * The search used to rebuild each candidate at location midnight while the
 * cluster bounds come from `dateOnly` (UTC midnight); those are different
 * instants under a non-zero UTC offset, so a start on the cluster's first day
 * read as sitting *before* the cluster ahead of UTC — no conflict reported, and
 * the confirmed replacement left it in place. `withinPeriodCluster`
 * (`internal/services/cycle_start_policy.go`) now re-anchors the compared day to
 * the bounds' own UTC midnight, and the offset-parameterized guarantee lives in
 * the service regression (`cycle_start_policy_boundary_test.go`), which pins
 * both cluster edges against a UTC+1 and a UTC-5 location.
 *
 * This spec runs in whatever timezone the runner's browser reports (pinned by
 * `registerAndOnboardWithStartDaysAgo`), so what it adds over that regression is the
 * end-to-end path across the first-day position — the hint, the replace
 * confirmation, and the clearing pass that must remove that start once the owner
 * accepts. On a UTC runner (CI) the two midnights coincide and the position is
 * no harder than any other; on a machine ahead of UTC — Europe/Belgrade, where
 * this seed was run — it is precisely the day the old comparison dropped.
 *
 * Seeding goes through the API with an explicit `Origin` (the CSRF middleware
 * validates it and `page.request.*` sends none of its own) rather than through
 * the dashboard's save button: the button is being removed with the autosave
 * work, and this spec's subject is the hint, not the save control.
 */

async function csrfToken(page: Page): Promise<string> {
  return (await page.locator('meta[name="csrf-token"]').getAttribute('content')) ?? '';
}

async function savePeriodDay(page: Page, isoDate: string): Promise<void> {
  const response = await page.request.put(`/api/v1/days/${isoDate}`, {
    headers: {
      ...apiOriginHeader(page),
      'X-CSRF-Token': await csrfToken(page),
      'Content-Type': 'application/json',
    },
    data: { is_period: true, flow: 'medium' },
  });
  expect(response.status(), `save period day on ${isoDate}`).toBeLessThan(400);
}

async function markCycleStartViaAPI(
  page: Page,
  isoDate: string,
  markUncertain = false
): Promise<void> {
  // Local on purpose, unlike the other seeding helpers: `replace_existing=false`
  // is what makes this seed day conflict-free, so a rejected replace surfaces as
  // a broken precondition instead of being papered over — `stats-helpers`'
  // exported helper of the same name sends `true`. The endpoint sets is_period
  // AND cycle_start on the day, which is what makes it the explicit anchor.
  const response = await page.request.post(`/api/v1/days/${isoDate}/cycle-start`, {
    headers: {
      ...apiOriginHeader(page),
      'X-CSRF-Token': await csrfToken(page),
      'Content-Type': 'application/x-www-form-urlencoded',
    },
    form: { replace_existing: 'false', mark_uncertain: String(markUncertain) },
  });
  expect(response.status(), `mark cycle start on ${isoDate}`).toBeLessThan(400);
}

async function fetchDay(page: Page, isoDate: string): Promise<Record<string, unknown>> {
  const response = await page.request.get(`/api/v1/days/${isoDate}`, {
    headers: { Accept: 'application/json', ...apiOriginHeader(page) },
  });
  expect(response.status(), `GET day ${isoDate}`).toBe(200);
  return (await response.json()) as Record<string, unknown>;
}

const ANCHOR_DAYS_BACK = 16;
const BRIDGE_DAYS_BACK = [12, 8, 4, 0];

test.describe('Dashboard: cycle-start suggestion', () => {
  test('a period day far past a start the same bleeding already carries gets the calm suggestion, and only accepting it moves the cycle start', async ({
    page,
  }) => {
    test.slow();

    await registerAndOnboardWithStartDaysAgo(page, 'dashboard-cycle-start-suggestion', 40);
    const today = await todayISOFromDashboard(page);
    const anchorISO = shiftISODate(today, -ANCHOR_DAYS_BACK);

    // The anchor is written first and opens the cluster: nothing bleeding
    // precedes it, so it is the cluster's first day, which is the position the
    // conflict search and the clearing pass must both see.
    await markCycleStartViaAPI(page, anchorISO);
    for (const daysBack of BRIDGE_DAYS_BACK) {
      await savePeriodDay(page, shiftISODate(today, -daysBack));
    }

    await page.goto('/dashboard');
    await expect(page).toHaveURL(/\/dashboard$/);

    // Positive anchor first: the journal renders and today is the period day the
    // policy needs, so the absent question below is the policy staying quiet
    // rather than a page that failed to load.
    await expect(page.locator('[data-period-toggle]')).toBeChecked();

    // The hint lives with the manual control it points at, so scope it there —
    // the block below the journal keeps its hooks while the dashboard above the
    // journal is being reshaped.
    const suggestion = page.locator('#dashboard-cycle-start [data-cycle-start-suggestion]');
    await expect(suggestion).toHaveCount(1);
    await expect(suggestion).toBeVisible();
    await expect(suggestion).toHaveAttribute(
      'data-notice-key',
      'dashboard.cycle_start_suggestion'
    );
    await expect(suggestion).toHaveText(localeText('en', 'dashboard.cycle_start_suggestion'));

    // The distinction this state is defined by: no inline one-tap question.
    await expect(page.locator('[data-cycle-start-question]')).toHaveCount(0);

    const manualStartButton = page.locator('[data-dashboard-cycle-start-button]');
    await expect(manualStartButton).toBeVisible();

    // The dialog copy comes from the catalogue, with the two dates taken from
    // the server-rendered policy node — the same substitution the client makes
    // (`formatCycleStartMessage` replaces one `%s` per value, in order).
    const policy = page.locator('#dashboard-cycle-start [data-cycle-start-policy]');
    await expect(policy).toHaveCount(1);
    await expect(policy).toHaveAttribute('data-cycle-start-conflict', 'true');
    const conflictDate = ((await policy.getAttribute('data-cycle-start-conflict-date')) ?? '').trim();
    const targetDate = ((await policy.getAttribute('data-cycle-start-target-date')) ?? '').trim();
    expect(conflictDate, 'the policy node must carry the competing start date').not.toBe('');
    expect(targetDate, 'the policy node must carry the target date').not.toBe('');
    const expectedReplaceMessage = localeText('en', 'dashboard.cycle_start_replace_message')
      .replace('%s', conflictDate)
      .replace('%s', targetDate);

    // Dismissing the offer must recompute nothing. An unchanged-looking page is
    // a weaker claim than it looks — it also holds when the POST fired and
    // succeeded — so record the wire across the whole day surface, and reload
    // inside the window so anything the cancelled click was going to issue has
    // had its chance.
    const dismissedRequests = await mutatingRequestsDuring(
      page,
      (pathname) => pathname.startsWith('/api/v1/days/'),
      async () => {
        await manualStartButton.click();
        await expect(page.locator('#confirm-modal-message')).toHaveText(expectedReplaceMessage);
        await expect(page.locator('#confirm-modal-accept')).toHaveText(
          localeText('en', 'dashboard.cycle_start_replace_accept')
        );
        await cancelConfirmDialog(page);

        await page.reload();
        await expect(suggestion).toBeVisible();
      }
    );
    expect(dismissedRequests, 'dismissing the suggestion must issue no day mutation').toEqual([]);

    const dismissedToday = await fetchDay(page, today);
    expect(dismissedToday.cycle_start, 'today must stay a plain period day').toBe(false);
    expect(dismissedToday.is_period, 'today must stay a period day').toBe(true);
    const dismissedAnchor = await fetchDay(page, anchorISO);
    expect(dismissedAnchor.cycle_start, 'the recorded start must stay where it was').toBe(true);

    // Accepting is the answer the hint points at: the manual control, through
    // its replace confirmation.
    const reloaded = page.waitForEvent('load');
    reloaded.catch(() => undefined);
    const [request] = await Promise.all([
      page.waitForRequest(
        (candidate) =>
          candidate.method() === 'POST' &&
          candidate.url().includes(`/api/v1/days/${today}/cycle-start?source=dashboard`)
      ),
      (async () => {
        await manualStartButton.click();
        await expect(page.locator('#confirm-modal-message')).toHaveText(expectedReplaceMessage);
        await page.locator('#confirm-modal-accept').click();
      })(),
    ]);
    const response = await request.response();
    expect(
      response,
      `expected a response for POST /api/v1/days/${today}/cycle-start?source=dashboard`
    ).not.toBeNull();
    expect(
      response!.ok(),
      `POST /api/v1/days/${today}/cycle-start?source=dashboard failed with ${response!.status()}`
    ).toBeTruthy();
    // The handler answers HTMX with HX-Refresh, so the dashboard reloads itself;
    // let that settle before reading state. The reload is awaited as the load
    // event it ends in; the dashboard fetches nothing through htmx on load.
    await reloaded;
    await expectNoHtmxRequestInFlight(page);

    const markedToday = await fetchDay(page, today);
    expect(markedToday.cycle_start, 'accepting must mark today as the cycle start').toBe(true);
    expect(markedToday.is_period, 'accepting must keep today a period day').toBe(true);
    const replacedAnchor = await fetchDay(page, anchorISO);
    expect(
      replacedAnchor.cycle_start,
      'the replaced start inside the cluster must be cleared'
    ).toBe(false);

    await page.goto('/dashboard');
    await expect(page).toHaveURL(/\/dashboard$/);
    // Positive anchor again: the block still renders, so the hint is gone
    // because today is now the cycle start, not because the section vanished.
    await expect(page.locator('[data-dashboard-cycle-start-button]')).toBeVisible();
    await expect(page.locator('[data-cycle-start-suggestion]')).toHaveCount(0);
    await expect(page.locator('[data-cycle-start-question]')).toHaveCount(0);
  });

  // The period carries two starts, -16 and an uncertain one on -4. One of them
  // goes in another tab while the question is open.
  test('the replace question names every start, and an answer to an outdated one changes nothing and asks again', async ({
    page,
  }) => {
    test.slow();

    await registerAndOnboardWithStartDaysAgo(page, 'dashboard-cycle-start-stale-replace', 40);
    const today = await todayISOFromDashboard(page);
    const firstISO = shiftISODate(today, -ANCHOR_DAYS_BACK);
    const secondISO = shiftISODate(today, -4);
    // Both are marked while they are still separate periods, so neither
    // competes with the other; the days between join them afterwards.
    await markCycleStartViaAPI(page, firstISO);
    await markCycleStartViaAPI(page, secondISO, true);
    for (const daysBack of [12, 8, 6, 2, 0]) {
      await savePeriodDay(page, shiftISODate(today, -daysBack));
    }
    const second = await fetchDay(page, secondISO);
    expect(second.cycle_start, 'seed: the second start').toBe(true);
    expect(second.is_uncertain, 'seed: the second start is uncertain').toBe(true);

    await page.goto('/dashboard');
    const policy = page.locator('#dashboard-cycle-start [data-cycle-start-policy]');
    const button = page.locator('[data-dashboard-cycle-start-button]');
    const message = page.locator('#confirm-modal-message');
    const dates = ((await policy.getAttribute('data-cycle-start-conflict-date')) ?? '').trim();
    const targetDate = ((await policy.getAttribute('data-cycle-start-target-date')) ?? '').trim();
    const [firstDate = '', secondDate = '', ...rest] = dates.split('; ');
    expect(rest, 'the question names two starts').toEqual([]);
    expect(secondDate).toContain(`(${localeText('en', 'dashboard.cycle_start_uncertain')})`);
    await expect(page.locator('#dashboard-cycle-start input[name="replace_dates"]')).toHaveValue(
      `${firstISO},${secondISO}`
    );

    await button.click();
    await expect(message).toHaveText(
      localeText('en', 'dashboard.cycle_start_replace_all_message')
        .replace('%s', dates)
        .replace('%s', targetDate)
    );

    const removed = await page.request.delete(`/api/v1/days/${secondISO}`, {
      headers: { ...apiOriginHeader(page), 'X-CSRF-Token': await csrfToken(page) },
    });
    expect(removed.status(), 'the other tab removes the second start').toBeLessThan(400);

    const isMark = (url: string) => url.includes(`/api/v1/days/${today}/cycle-start`);
    const reloaded = page.waitForEvent('load');
    const refused = page.waitForResponse((response) => isMark(response.url()));
    await acceptCycleStartConfirms(page);
    expect((await refused).status(), 'the outdated answer is refused').toBe(409);
    await reloaded;
    await expect(
      page.getByText(localeText('en', 'cycle start replace required'), { exact: true })
    ).toBeVisible();
    expect((await fetchDay(page, firstISO)).cycle_start, 'the first start is kept').toBe(true);
    expect((await fetchDay(page, today)).cycle_start, 'today is not marked').toBe(false);

    const reloadedAgain = page.waitForEvent('load');
    const accepted = page.waitForResponse((response) => isMark(response.url()));
    await button.click();
    await expect(message).toHaveText(
      localeText('en', 'dashboard.cycle_start_replace_message')
        .replace('%s', firstDate)
        .replace('%s', targetDate)
    );
    await acceptCycleStartConfirms(page);
    expect((await accepted).ok(), 'the current answer is accepted').toBeTruthy();
    await reloadedAgain;
    expect((await fetchDay(page, firstISO)).cycle_start, 'the first start is replaced').toBe(false);
    expect((await fetchDay(page, today)).cycle_start, 'today is the cycle start').toBe(true);
  });
});

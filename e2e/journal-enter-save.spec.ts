import { expect, test, type Page } from './support/fixtures';
import { apiOriginHeader } from './support/auth-helpers';
import { at } from './support/defined';
import { registerAndOnboardWithStartDaysAgo, todayISOFromDashboard } from './support/stats-helpers';

/**
 * Enter in a journal field sends the day through the journal's own save. While
 * that save is not accepted, the page does not reload over the typed value:
 * not on the new day, not by a cycle-start mark, not by a goal switch. While it
 * is open, newer text waits for its answer, and leaves with a page that closes.
 */

async function patchJSON(page: Page, path: string, data: object): Promise<void> {
  const csrf = (await page.locator('meta[name="csrf-token"]').getAttribute('content')) ?? '';
  const response = await page.request.fetch(path, {
    method: 'PATCH',
    headers: { ...apiOriginHeader(page), 'X-CSRF-Token': csrf, 'Content-Type': 'application/json' },
    data,
  });
  expect(response.status(), path).toBeLessThan(400);
}

/** Today's journal with an entry stored, the temperature shown and every block open. */
async function openJournal(page: Page) {
  await registerAndOnboardWithStartDaysAgo(page, 'journal-enter', 40);
  const today = await todayISOFromDashboard(page);
  await patchJSON(page, '/api/v1/users/current/tracking', { track_bbt: true, hide_notes_field: false, temperature_unit: 'c' });
  await patchJSON(page, `/api/v1/days/${today}`, { bbt: 36.5, notes: 'written' });
  await page.goto('/dashboard');
  const form = page.locator('[data-dashboard-save-form]');
  await form.evaluate((node) => {
    node.querySelectorAll('details').forEach((details) => {
      details.open = true;
    });
  });
  return {
    today,
    temperature: form.locator('[name="bbt"]'),
    notes: form.locator('[name="notes"]'),
    status: page.locator('[data-dashboard-autosave-indicator]'),
  };
}

async function storedDay(page: Page, day: string): Promise<{ bbt?: number; notes?: string }> {
  const response = await page.request.get(`/api/v1/days/${day}`, { headers: { Accept: 'application/json' } });
  expect(response.status()).toBe(200);
  return (await response.json()) as { bbt?: number; notes?: string };
}

/** The server stores each save at once; the page gets each answer when it is given. */
async function holdAnswers(page: Page, day: string) {
  const answers: (() => void)[] = [];
  await page.route(`**/api/v1/days/${day}*`, async (route) => {
    if (route.request().method() !== 'PATCH') {
      await route.fallback();
      return;
    }
    const response = await route.fetch();
    await new Promise<void>((resolve) => {
      answers.push(resolve);
    });
    await route.fulfill({ response });
  });
  return answers;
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

test('no field of the journal sends the day through htmx', async ({ page }) => {
  test.slow();
  const { today, temperature } = await openJournal(page);
  const fields = await page.evaluate(() => {
    const form = document.querySelector<HTMLFormElement>('[data-dashboard-save-form]')!;
    document.documentElement.dataset.htmxSaves = '0';
    document.addEventListener('htmx:config:request', (event) => {
      if (event.target === form) {
        document.documentElement.dataset.htmxSaves = String(Number(document.documentElement.dataset.htmxSaves) + 1);
      }
    });
    return [...form.elements]
      .filter((field) => field instanceof HTMLInputElement && field.type !== 'hidden' && field.offsetParent !== null && !field.disabled)
      .map((field) => (field as HTMLInputElement).name)
      .filter((name, index, names) => name !== '' && names.indexOf(name) === index);
  });
  expect(fields).toEqual(expect.arrayContaining(['bbt', 'mood', 'is_period']));

  await temperature.fill('36.61');
  const saved = page.waitForResponse((response) => response.request().method() === 'PATCH' && response.url().includes(`/days/${today}`));
  await temperature.press('Enter');
  expect((await saved).status()).toBe(200);
  for (const name of fields) {
    await page.locator(`[data-dashboard-save-form] [name="${name}"]:visible`).first().press('Enter');
  }
  await page.evaluate(() => document.querySelector<HTMLFormElement>('[data-dashboard-save-form]')!.requestSubmit());
  await expect(page.locator('html')).toHaveAttribute('data-htmx-saves', '0');
});

for (const [way, reloadBy] of Object.entries(WAYS)) {
  test(`a value refused after Enter outlives ${way}`, async ({ browserErrors, page }) => {
    test.slow();
    browserErrors.allow(
      /^console\.error: Failed to load resource: the server responded with a status of 503/,
      'this test refuses the saves, and the browser logging that answer is the behaviour under test'
    );
    const { today, temperature } = await openJournal(page);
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
    });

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
    expect((await storedDay(page, today)).bbt).toBe(36.61);
  });
}

for (const entered of [true, false]) {
  test(`text newer than an open save goes out ${entered ? 'with its answer after Enter' : 'two seconds after its answer'}`, async ({ page }) => {
    test.slow();
    const { today, temperature, notes, status } = await openJournal(page);
    const answers = await holdAnswers(page, today);
    // The page's own time stands, so what goes out did not wait for it. The moment
    // to stop at must still lie ahead when a busy browser gets there.
    await page.clock.install();
    await page.clock.pauseAt(Date.now() + 60_000);

    await temperature.fill('36.61');
    await temperature.press('Enter');
    await expect.poll(() => answers.length).toBe(1);
    await notes.fill('newer');
    if (entered) {
      await temperature.press('Enter');
    }
    await expect(status).toHaveAttribute('data-autosave-state', 'saving');
    await status.evaluate((node) => {
      new MutationObserver((changes) => {
        const states = changes.map((change) => change.oldValue).concat(node.getAttribute('data-autosave-state'));
        document.documentElement.dataset.statesSeen = `${document.documentElement.dataset.statesSeen ?? ''} ${states.join(' ')}`;
      }).observe(node, { attributeFilter: ['data-autosave-state'], attributeOldValue: true });
    });

    at(answers, 0)();
    if (entered) {
      await expect.poll(() => answers.length).toBe(2);
      const seen = await page.evaluate(() => document.documentElement.dataset.statesSeen ?? '');
      expect(seen, '"saved" would be read as said of the newer text').not.toContain('saved');
    } else {
      await expect(status).toHaveAttribute('data-autosave-state', 'saved');
      await page.waitForTimeout(1_000);
      expect(answers.length, 'the usual two seconds have not passed').toBe(1);
      await expect
        .poll(async () => {
          await page.clock.runFor(500);
          return answers.length;
        })
        .toBe(2);
    }
    await expect(status).toHaveAttribute('data-autosave-state', 'saving');
    at(answers, 1)();
    await expect(status).toHaveAttribute('data-autosave-state', 'saved');
    expect(await storedDay(page, today)).toMatchObject({ bbt: 36.61, notes: 'newer' });

    await page.clock.resume();
    await page.locator('[data-dashboard-clear-button]').click();
    const cleared = page.waitForResponse((response) => response.request().method() === 'DELETE');
    await page.locator('#confirm-modal-accept').click();
    expect((await cleared).status()).toBeLessThan(400);
  });
}

test('leaving while a save sent with Enter hangs sends the newer text', async ({ page }) => {
  test.slow();
  const { today, temperature, notes } = await openJournal(page);
  let held = 0;
  let release: () => void = () => undefined;
  const released = new Promise<void>((resolve) => {
    release = resolve;
  });
  let arrivedLate: Promise<number> | undefined;
  await page.route(`**/api/v1/days/${today}*`, async (route) => {
    if (route.request().method() !== 'PATCH' || held > 0) {
      await route.fallback();
      return;
    }
    held += 1;
    arrivedLate = released.then(async () => (await route.fetch()).status());
    await arrivedLate;
    // The page that asked is gone by now.
    await route.abort().catch(() => undefined);
  });
  const prompts: string[] = [];
  page.on('dialog', (dialog) => {
    prompts.push(dialog.type());
    void dialog.accept();
  });

  await temperature.fill('36.61');
  await temperature.press('Enter');
  await expect.poll(() => held).toBe(1);
  await notes.fill('newer');
  await page.goto('/calendar');

  await expect.poll(() => storedDay(page, today)).toMatchObject({ bbt: 36.61, notes: 'newer' });
  expect(prompts, 'the save is open, so leaving asks').toEqual(['beforeunload']);
  release();
  expect(await arrivedLate, 'the older save comes too late').toBe(409);
  expect(await storedDay(page, today)).toMatchObject({ bbt: 36.61, notes: 'newer' });
});

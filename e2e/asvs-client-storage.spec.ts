import { expect, test, type Page } from './support/fixtures';
import {
  clickSignOut,
  completeOnboardingIfPresent,
  continueFromRecoveryCode,
  createCredentials,
  expectInlineRegisterRecoveryStep,
  readRecoveryCode,
  registerOwnerViaUI,
} from './support/auth-helpers';
import { ensureNotesFieldVisible } from './support/note-helpers';
import { expectNoHtmxRequestInFlight } from './support/stats-helpers';

const NOTE = 'CLIENTSTORAGECANARY';

// Everything a script of this origin may leave in the browser, with the shape
// of its value. A new key is a decision: is it safe on a shared browser?
const LOCAL_STORAGE: Record<string, RegExp> = {
  ovumcy_theme: /^(light|dark|system)$/,
  ovumcy_cycle_ring: /^(on|off)$/,
  ovumcy_cycle_ribbon: /^(on|off)$/,
  ovumcy_pwa_install_hidden_v1: /^[\w-]{1,20}$/,
};
const SESSION_STORAGE: Record<string, RegExp> = {
  // The account's pseudonym and the timezone.
  ovumcy_tz_synced: /^([\w-]+ )?[\w+/-]+$/,
  'ovumcy.settings.return-section': /^settings-[\w-]+$/,
  'ovumcy:focus-after-reload': /^\d+\|[^|]+$/,
  // A fixed sentence of the server, dropped by the page that shows it.
  'ovumcy:refusal-after-reload': /^\d+\|[^|]+$/,
};
const SCRIPT_READABLE_COOKIES: Record<string, RegExp> = {
  ovumcy_tz: /^[\w+/%-]+$/,
};

interface BrowserStores {
  local: Record<string, string>;
  session: Record<string, string>;
  cookies: Record<string, string>;
  other: string[];
}

async function readStores(page: Page): Promise<BrowserStores> {
  return page.evaluate(async () => {
    const entries = (storage: Storage) =>
      Object.fromEntries(
        Array.from({ length: storage.length }, (_, index) => storage.key(index) ?? '').map((key) => [
          key,
          storage.getItem(key) ?? '',
        ])
      );
    const workers = 'serviceWorker' in navigator ? await navigator.serviceWorker.getRegistrations() : [];
    return {
      local: entries(window.localStorage),
      session: entries(window.sessionStorage),
      cookies: Object.fromEntries(
        document.cookie
          .split('; ')
          .filter(Boolean)
          .map((pair) => [pair.slice(0, pair.indexOf('=')), pair.slice(pair.indexOf('=') + 1)])
      ),
      other: [
        ...(await window.indexedDB.databases()).map((database) => `indexedDB ${database.name}`),
        ...('caches' in window ? await window.caches.keys() : []).map((name) => `cache ${name}`),
        ...workers.map((worker) => `service worker ${worker.scope}`),
      ],
    };
  });
}

function expectOnlyDeclared(stores: BrowserStores, where: string): void {
  const declared: [string, Record<string, string>, Record<string, RegExp>][] = [
    ['localStorage', stores.local, LOCAL_STORAGE],
    ['sessionStorage', stores.session, SESSION_STORAGE],
    ['document.cookie', stores.cookies, SCRIPT_READABLE_COOKIES],
  ];
  for (const [store, found, allowed] of declared) {
    for (const [key, value] of Object.entries(found)) {
      expect(Object.keys(allowed), `${where}: an undeclared ${store} key`).toContain(key);
      expect(value, `${where}: ${store} ${key}`).toMatch(allowed[key]!);
    }
  }
  expect(stores.other, `${where}: IndexedDB, Cache Storage and service workers`).toEqual([]);
}

async function signUpAndSaveNote(page: Page, prefix: string) {
  const credentials = createCredentials(prefix);
  await registerOwnerViaUI(page, credentials);
  await expectInlineRegisterRecoveryStep(page);
  const recoveryCode = await readRecoveryCode(page);
  await continueFromRecoveryCode(page);
  await completeOnboardingIfPresent(page);
  await page.goto('/dashboard');
  const field = await ensureNotesFieldVisible(page, '#today-notes');
  const saved = page.waitForResponse(
    (response) => response.request().method() !== 'GET' && response.url().includes('/api/v1/days/') && response.ok()
  );
  await field.fill(NOTE);
  await field.blur();
  await saved;
  await page.reload();
  await expect(page.locator('#today-notes')).toHaveValue(NOTE);
  return { ...credentials, recoveryCode };
}

async function confirmSignOut(page: Page): Promise<void> {
  await clickSignOut(page);
  await page.locator('#confirm-modal-accept').click();
}

/** Markup and field values: what is on the page, shown or not. */
async function pageData(page: Page): Promise<string> {
  return page.evaluate(() =>
    [
      document.documentElement.outerHTML,
      ...Array.from(document.querySelectorAll('input, textarea'), (field) => (field as HTMLInputElement).value),
    ].join('\n')
  );
}

test.describe('ASVS client storage', () => {
  test('V14.3.3: browser storage holds declared preferences and no health or account data', async ({ page }) => {
    const owner = await signUpAndSaveNote(page, 'client-storage');
    for (const path of ['/dashboard', '/calendar', '/stats', '/settings']) {
      await page.goto(path);
      await expectNoHtmxRequestInFlight(page);
      const stores = await readStores(page);
      expectOnlyDeclared(stores, path);
      const dump = JSON.stringify(stores);
      for (const secret of [NOTE, owner.email, owner.password, owner.recoveryCode]) {
        expect(dump, path).not.toContain(secret);
      }
    }
  });

  for (const offline of [false, true]) {
    const title = offline
      ? 'V14.3.1: a sign-out the server never hears of takes the data off the screen, Back included'
      : 'V14.3.1: nothing of the account is left after sign-out, Back included';
    test(title, async ({ context, page }) => {
      const owner = await signUpAndSaveNote(page, 'client-storage-exit');
      await page.goto('/settings');

      await context.setOffline(offline);
      await confirmSignOut(page);
      if (offline) {
        await expect(page).toHaveURL(/^chrome-error:/);
      } else {
        await expect(page).toHaveURL(/\/login$/);
        const stores = await readStores(page);
        expectOnlyDeclared(stores, 'after sign-out');
        expect(stores.session).not.toHaveProperty('ovumcy_tz_synced');
        expect(stores.cookies).toEqual({});
      }

      for (let step = 0; step < 3; step += 1) {
        // Every page is sent with no-store, so Back has to ask the server.
        // Offline that ends on the browser's error page, which goBack reports
        // as a failure.
        await page.goBack().catch((error: unknown) => {
          if (!offline) {
            throw error;
          }
        });
        await expect(page).toHaveURL(offline ? /^chrome-error:/ : /\/login(#|$)/);
        const data = await pageData(page);
        expect(data).not.toContain(NOTE);
        expect(data).not.toContain(owner.email);
      }
    });
  }
});

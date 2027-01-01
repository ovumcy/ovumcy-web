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
  expectPlainTextContrastAA,
  expectTextContrastAA,
  WCAG_AA_GRAPHIC_CONTRAST,
} from './support/contrast-helpers';
import { isoToday, shiftISODate } from './support/iso-date-helpers';
import { openSettingsSection } from './support/settings-section-helpers';
import { openCalendarDayEditor } from './support/stats-helpers';

// The radio or checkbox behind a chip is transparent, so the chip has to carry
// the focus ring: an owner who moves with Tab and the arrows otherwise cannot
// see which option they are on.

async function registerOnboardedOwner(page: Page, prefix: string): Promise<void> {
  await registerOwnerViaUI(page, createCredentials(prefix));
  await expectInlineRegisterRecoveryStep(page);
  await readRecoveryCode(page);
  await continueFromRecoveryCode(page);
  await completeOnboardingIfPresent(page);
}

interface ChipRing {
  name: string;
  focused: boolean;
  outline: string;
  ratio: number;
}

/**
 * Focuses every rendered chip input inside `scope` and reads the ring its chip
 * paints. Disclosures are opened first: a control inside a closed one is not
 * rendered and cannot take focus.
 */
async function chipRings(page: Page, scope: string): Promise<ChipRing[]> {
  await page.locator(scope).first().waitFor();
  // `:focus-visible` follows the last input method, so it has to be the keyboard.
  await page.keyboard.press('Tab');
  return page.evaluate((selector) => {
    const channels = (value: string) => (value.match(/\d+(\.\d+)?/g) ?? []).map(Number);
    const lum = (value: string) => {
      const [r = NaN, g = NaN, b = NaN] = channels(value).map((c) => {
        const s = c / 255;
        return s <= 0.03928 ? s / 12.92 : ((s + 0.055) / 1.055) ** 2.4;
      });
      return 0.2126 * r + 0.7152 * g + 0.0722 * b;
    };
    const card = (() => {
      const probe = document.createElement('span');
      probe.style.backgroundColor = 'var(--bg-card)';
      document.body.appendChild(probe);
      const value = getComputedStyle(probe).backgroundColor;
      probe.remove();
      return lum(value);
    })();

    const rings: ChipRing[] = [];
    for (const root of document.querySelectorAll(selector)) {
      for (const disclosure of root.querySelectorAll('details')) {
        disclosure.open = true;
      }
      for (const input of root.querySelectorAll<HTMLInputElement>('input.choice-input')) {
        const chip = input.nextElementSibling;
        if (input.disabled || !chip || chip.getClientRects().length === 0) {
          continue;
        }
        input.focus();
        const style = getComputedStyle(chip);
        const ring = lum(style.outlineColor);
        rings.push({
          name: input.name || Object.keys(input.dataset).join(' '),
          focused: document.activeElement === input,
          outline: `${style.outlineStyle} ${style.outlineWidth}`,
          ratio: (Math.max(ring, card) + 0.05) / (Math.min(ring, card) + 0.05),
        });
      }
    }
    return rings;
  }, scope);
}

function expectRingOnEvery(rings: ChipRing[], names: string[], label: string): void {
  const met = new Set(rings.map((ring) => ring.name));
  for (const name of names) {
    expect([...met], `${label}: no "${name}" option was measured`).toContain(name);
  }
  for (const ring of rings) {
    expect(ring.focused, `${label}: "${ring.name}" took focus`).toBe(true);
    expect(ring.outline, `${label}: ring on "${ring.name}"`).toBe('solid 2px');
    expect(ring.ratio, `${label}: ring contrast on "${ring.name}"`).toBeGreaterThanOrEqual(
      WCAG_AA_GRAPHIC_CONTRAST
    );
  }
}

test.describe('Chip focus ring and status colours', () => {
  for (const theme of ['light', 'dark'] as const) {
    test(`every chip shows the keyboard focus in the ${theme} theme`, async ({ page }) => {
      // Five pages on one account.
      test.setTimeout(90_000);
      await registerOnboardedOwner(page, `chip-focus-${theme}`);
      await page.goto('/dashboard');
      await applyTheme(page, theme);
      expectRingOnEvery(
        await chipRings(page, 'form[data-dashboard-save-form]'),
        ['flow', 'mood', 'symptom_ids', 'sex_activity', 'pregnancy_test'],
        'dashboard'
      );

      await openCalendarDayEditor(page, shiftISODate(isoToday(), -3));
      expectRingOnEvery(
        await chipRings(page, '#day-editor form'),
        ['flow', 'mood', 'symptom_ids', 'sex_activity', 'pregnancy_test'],
        'day editor'
      );

      for (const [section, names] of [
        ['settings-cycle', ['age_group', 'usage_goal']],
        ['settings-interface', ['theme', 'language']],
        ['settings-tracking', ['temperature_unit', 'week_starts_on']],
      ] as const) {
        await openSettingsSection(page, section);
        expectRingOnEvery(await chipRings(page, `#${section}`), [...names], section);
      }
    });

    test(`status texts clear 4.5:1 in the ${theme} theme`, async ({ page }) => {
      test.setTimeout(60_000);
      await registerOnboardedOwner(page, `status-contrast-${theme}`);
      await page.goto('/dashboard');
      await applyTheme(page, theme);

      // The badge needs a fertile window and an observation, and the error state
      // a failed save; the colours are the subject here, so each is painted
      // where the page draws it.
      await page.evaluate(() => {
        const status = document.querySelector('.dashboard-status-item')?.parentElement;
        for (const variant of ['warning', 'positive']) {
          const badge = document.createElement('span');
          badge.className = `dashboard-status-item dashboard-status-item-${variant}`;
          badge.textContent = variant;
          status?.appendChild(badge);
        }
        const indicator = document.querySelector('[data-dashboard-autosave-indicator]');
        for (const state of ['saving', 'saved', 'error']) {
          const copy = indicator?.cloneNode() as HTMLElement | undefined;
          if (copy) {
            copy.dataset.autosaveState = state;
            copy.textContent = state;
            indicator?.parentElement?.appendChild(copy);
          }
        }
      });
      for (const variant of ['warning', 'positive']) {
        await expectTextContrastAA(page, `.dashboard-status-item-${variant}`, `${variant} badge`);
      }
      for (const state of ['saving', 'saved', 'error']) {
        await expectPlainTextContrastAA(
          page,
          `.dashboard-autosave-indicator[data-autosave-state="${state}"]`,
          `autosave ${state}`
        );
      }

      await openCalendarDayEditor(page, shiftISODate(isoToday(), -3));
      const remove = page.locator('[data-day-delete-button]');
      await expectPlainTextContrastAA(page, '[data-day-delete-button]', 'delete entry');
      await remove.hover();
      await expectPlainTextContrastAA(page, '[data-day-delete-button]', 'delete entry, hovered');
    });
  }
});

import { expect, test, type Page } from './support/fixtures';
import {
  completeOnboardingIfPresent,
  continueFromRecoveryCode,
  createCredentials,
  expectInlineRegisterRecoveryStep,
  registerOwnerViaUI,
} from './support/auth-helpers';
import { localeText } from './support/locale-helpers';
import {
  onboardingShortcut,
  onboardingStepOneSubmit,
} from './support/onboarding-helpers';
import { openSettingsSection } from './support/settings-section-helpers';

// What a person who does not see the page is told about it: the question a
// choice answers, and the hints that appear while a length slider moves.

async function registerUpToOnboarding(page: Page, prefix: string): Promise<void> {
  await registerOwnerViaUI(page, createCredentials(prefix));
  await expectInlineRegisterRecoveryStep(page);
  await continueFromRecoveryCode(page);
}

/** Keeps every text that arrives in a live region the page already had. */
async function listenToLiveRegions(page: Page): Promise<void> {
  await page.evaluate(() => {
    const heard: string[] = [];
    (window as unknown as { __heard: string[] }).__heard = heard;
    const regions = document.querySelectorAll('[aria-live], [role="status"], [role="alert"]');
    regions.forEach((region) => {
      new MutationObserver(() => {
        const text = (region as HTMLElement).innerText.replace(/\s+/g, ' ').trim();
        if (text) {
          heard.push(text);
        }
      }).observe(region, { childList: true, characterData: true, subtree: true });
    });
  });
}

async function heard(page: Page): Promise<string[]> {
  return page.evaluate(() => (window as unknown as { __heard: string[] }).__heard.slice());
}

/** Longer than the rest the page waits for before it speaks. */
const AFTER_THE_REST_MS = 1500;

async function expectHintsSpokenOnlyAtRest(page: Page, slider: string, hint: string): Promise<void> {
  const range = page.locator(slider);
  await listenToLiveRegions(page);

  // 90 down to 15: the hint for a short cycle appears on the way.
  await range.focus();
  await range.press('End');
  await range.press('Home');
  await expect(page.getByText(hint).filter({ visible: true }).first()).toBeVisible();
  expect(await heard(page), 'nothing is spoken while the slider moves').toEqual([]);
  await expect.poll(() => heard(page), { message: 'the hint is spoken once the slider rests' }).toEqual([hint]);

  // Eight more steps, all of them under the same hint: it is not said again.
  for (let step = 0; step < 8; step += 1) {
    await range.press('ArrowRight');
  }
  await expect(range).toHaveValue('23');
  await page.waitForTimeout(AFTER_THE_REST_MS);
  expect(await heard(page), 'a hint that stays is spoken once').toEqual([hint]);

  // Gone and back again is news.
  await range.press('ArrowRight');
  await expect(range).toHaveValue('24');
  await page.waitForTimeout(AFTER_THE_REST_MS);
  await range.press('ArrowLeft');
  await expect.poll(() => heard(page), { message: 'a hint that came back is spoken' }).toEqual([hint, hint]);
}

test.describe('Questions and hints for a person who listens', () => {
  test('settings: the age and goal choices carry their question', async ({ page }) => {
    await registerUpToOnboarding(page, 'spoken-settings');
    await completeOnboardingIfPresent(page);
    await openSettingsSection(page, 'settings-cycle');

    for (const [title, hint, answer] of [
      ['settings.age_group.title', 'settings.age_group.hint', 'settings.age_group.under_40'],
      ['settings.goal.title', 'settings.goal.hint', 'settings.goal.trying'],
    ] as const) {
      const question = page.getByRole('radiogroup', { name: localeText('en', title), exact: true });
      // Soft here and below, so that a lost question does not hide a lost hint.
      await expect.soft(question).toHaveAccessibleDescription(localeText('en', hint));
      await expect.soft(
        question.getByRole('radio', { name: localeText('en', answer), exact: true })
      ).toBeVisible();
    }

    await expectHintsSpokenOnlyAtRest(
      page,
      '#settings-cycle-length',
      localeText('en', 'settings.cycle.info_cycle_short')
    );
  });

  test('onboarding: the goal choice carries its question and the hints are spoken', async ({
    page,
  }) => {
    await registerUpToOnboarding(page, 'spoken-onboarding');
    await onboardingShortcut(page, 'yesterday').click();
    await onboardingStepOneSubmit(page).click();
    await expect(page.locator('[data-onboarding-panel="2"]')).toBeVisible();

    const question = page.getByRole('radiogroup', {
      name: localeText('en', 'onboarding.step2.usage_goal'),
      exact: true,
    });
    await expect.soft(
      question.getByRole('radio', { name: localeText('en', 'settings.goal.trying'), exact: true })
    ).toBeVisible();

    await expectHintsSpokenOnlyAtRest(
      page,
      '#cycle-length',
      localeText('en', 'onboarding.step2.info_cycle_short')
    );
  });
});

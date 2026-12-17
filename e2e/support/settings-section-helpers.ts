import { expect, type Locator, type Page } from '@playwright/test';

/**
 * Opens /settings on one section card and returns that card.
 *
 * A wide screen (min-width 1024px, JS on) shows ONE section card beside the
 * index: the one holding the URL hash target, else the first. Every other card
 * is display:none, so a spec reaching into a card other than the first must
 * name it. A phone folds every card instead, and the hash target's card is
 * opened on load; a card still closed is unfolded here the way a person would,
 * by its summary. Between 641px and 1023px, and without JS, every card is
 * shown and the hash only scrolls.
 *
 * `hashTarget` may name a block INSIDE the card (`settings-interface-status`):
 * the card holding it becomes current.
 */
export async function openSettingsSection(
  page: Page,
  sectionId: string,
  hashTarget: string = sectionId,
): Promise<Locator> {
  await page.goto(`/settings#${hashTarget}`);
  return revealSettingsSection(page, sectionId);
}

/**
 * Makes `sectionId` the shown, open card of a /settings page that is already
 * loaded (after a reload or redirect that dropped the hash, say).
 */
export async function revealSettingsSection(page: Page, sectionId: string): Promise<Locator> {
  const card = page.locator(`#${sectionId}`);
  await card.waitFor({ state: 'attached' });
  if (!(await card.isVisible())) {
    // Give the page script a beat to mark the hash's card before falling back
    // to the index link, which is what a person on a wide screen would click.
    await page.waitForLoadState('load');
    if (!(await card.isVisible())) {
      await page.locator(`[data-settings-section-nav] a[href="#${sectionId}"]`).first().click();
    }
  }
  await expect(card).toBeVisible();
  if (!(await card.evaluate((node) => (node as HTMLDetailsElement).open))) {
    await card.locator(':scope > summary').click();
  }
  return card;
}

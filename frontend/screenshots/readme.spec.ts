import { expect, test } from '@playwright/test';
import type { Page } from '@playwright/test';

// The README's screenshots. Each one is a view of the browser tests' fixture,
// written to docs/screenshots.
const OUT = '../docs/screenshots';

// Animation is switched off so each picture is the same one every run.
test.beforeEach(async ({ page }) => {
  await page.emulateMedia({ reducedMotion: 'reduce', colorScheme: 'light' });
});

async function open(page: Page, title: string, step = 0): Promise<void> {
  await page.goto('/');
  await page.getByRole('button', { name: new RegExp(title) }).click();
  await expect(page.getByRole('heading', { level: 1, name: title })).toBeVisible();
  if (step > 0) {
    await page.locator('.step').nth(step).click();
  }
}

/** Shiki's colors arrive after the plain text. */
async function highlighted(page: Page): Promise<void> {
  await expect(page.locator('.row .text span[style]').first()).toBeVisible();
}

async function capture(page: Page, name: string): Promise<void> {
  await page.evaluate(() => document.fonts.ready);
  await page.screenshot({ path: `${OUT}/${name}.png` });
}

test('a tour: steps, code, the system map and the narrative', async ({ page }) => {
  await open(page, 'Reading an item');
  await expect(page.getByRole('region', { name: 'System map' }).locator('svg')).toBeVisible();
  await expect(page.locator('.row.band')).toContainText('func (h *Handler) GetItem');
  await highlighted(page);
  await capture(page, 'tour');
});

test('the same tour in dark mode, on a step whose code has moved', async ({ page }) => {
  await page.emulateMedia({ reducedMotion: 'reduce', colorScheme: 'dark' });
  await open(page, 'Reading an item', 1);
  await expect(page.getByRole('region', { name: 'System map' }).locator('svg')).toBeVisible();
  await expect(page.locator('.row.band')).toContainText('const MAX_ATTEMPTS = 5;');
  await highlighted(page);
  await capture(page, 'tour-dark');
});

test('drift: the code a step was written against, beside the code now', async ({ page }) => {
  await open(page, 'Reading an item', 4);
  await expect(page.locator('.crumbs .badge')).toHaveText('Code changed');
  await page.getByRole('button', { name: 'Then / Now' }).click();
  await expect(page.locator('.compare .side')).toHaveCount(2);
  await highlighted(page);
  await capture(page, 'drift');
});

test('a plan: the code as a change would leave it', async ({ page }) => {
  await open(page, 'Batching purges', 2);
  await expect(page.locator('.row.band')).toContainText('h.batcher.Add(item.ID)');
  await expect(page.locator('.row.band')).toBeInViewport();
  await highlighted(page);
  await capture(page, 'plan');
});

test('a feature flag: what it serves, rule by rule', async ({ page }) => {
  await open(page, 'Flags that steer the API');
  const card = page.locator('.flag-card').first();
  await expect(card).toHaveAttribute('data-state', 'on');
  await card.locator('details.decides > summary').click();
  await expect(card.locator('.steps > li')).toHaveCount(5);
  await highlighted(page);
  await capture(page, 'flag');
});

test('an animated visual, part way through', async ({ page }) => {
  await open(page, 'Every kind of visual');
  const seq = page.locator('[data-visual="sequence"]');
  await seq.getByRole('slider', { name: 'Scrub' }).fill('2');
  await expect(seq.locator('.count')).toHaveText('3 / 4');
  await capture(page, 'visual');
});

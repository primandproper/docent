import { expect, test } from '@playwright/test';
import type { Page } from '@playwright/test';

const MAIN = 'Cache invalidation, end to end';

async function openMain(page: Page): Promise<void> {
  await page.goto('/');
  await page.getByRole('button', { name: new RegExp(MAIN) }).click();
  await expect(page.getByRole('heading', { level: 1, name: MAIN })).toBeVisible();
}

function currentStep(page: Page) {
  return page.locator('[aria-current="step"]');
}

function pane(page: Page) {
  return page.getByRole('region', { name: 'Ask an agent' });
}

/** What the terminal is showing. */
function screen(page: Page) {
  return pane(page).locator('.xterm-rows');
}

test.describe('asking an agent', () => {
  test('nothing is started until the reader starts it', async ({ page }) => {
    await openMain(page);
    await expect(pane(page)).toHaveCount(0);

    await page.keyboard.press('a');
    await expect(pane(page)).toBeVisible();
    await expect(pane(page)).toContainText('Ask Claude Code about this tour');
    await expect(pane(page)).toContainText("It can't change a file, run a command or fetch a page.");
    expect(await page.evaluate(() => window.agentsStarted)).toEqual([]);

    // With the pane open and nothing running, the tour's keys are still the tour's.
    await page.keyboard.press('j');
    await expect(currentStep(page)).toContainText('2');
  });

  test('Start runs the picked agent on the open tour, and its terminal takes the keyboard', async ({ page }) => {
    await openMain(page);
    await page.getByRole('button', { name: 'Ask', exact: true }).click();
    await pane(page).getByRole('button', { name: 'Start' }).click();

    await expect(screen(page)).toContainText('Claude Code is ready.');
    await expect(pane(page)).toContainText('Read-only');

    const started = await page.evaluate(() => window.agentsStarted);
    expect(started).toHaveLength(1);
    expect(started[0]).toMatch(/^claude on .*\.tour at \d+x\d+$/);

    // Keys go to the agent now: j is a letter, not the next step.
    const step = await currentStep(page).textContent();
    await page.keyboard.type('just a question');
    await page.keyboard.press('Enter');
    await expect(screen(page)).toContainText('You said: just a question');
    await expect(currentStep(page)).toHaveText(step ?? '');

    // Escape is the agent's too: the tour stays open.
    await page.keyboard.press('Escape');
    await expect(page.getByRole('heading', { level: 1, name: MAIN })).toBeVisible();
  });

  test("keys pressed straight after Start are never the tour's", async ({ page }) => {
    await openMain(page);
    await page.keyboard.press('j');
    await page.keyboard.press('a');
    await pane(page).getByRole('button', { name: 'Start' }).click();
    // No waiting for the agent: o would open the editor and j would leave the step.
    await page.keyboard.type('oj');

    await expect(screen(page)).toContainText('Claude Code is ready.');
    await expect(currentStep(page)).toContainText('2');
    expect(await page.evaluate(() => window.openedInEditor)).toEqual([]);
  });

  test('Start waits for the terminal to load, so the agent always gets the keyboard', async ({ page }) => {
    // A slow machine: the terminal's code arrives well after the pane does.
    await page.route('**/assets/xterm-*.js', async (route) => {
      await new Promise((resolve) => setTimeout(resolve, 1500));
      await route.continue();
    });
    await openMain(page);
    await page.keyboard.press('a');

    const start = pane(page).getByRole('button', { name: 'Start' });
    await expect(start).toBeDisabled();
    await start.click();
    await page.keyboard.type('/exit');
    await page.keyboard.press('Enter');

    // Had / gone to the tour, it would have closed it for the search box.
    await expect(screen(page)).toContainText('[Claude Code stopped]');
    await expect(page.getByRole('heading', { level: 1, name: MAIN })).toBeVisible();
  });

  test('Ask about this step starts a question with the step number, and nothing of the tour', async ({ page }) => {
    await openMain(page);
    await page.keyboard.press('j');
    await page.keyboard.press('a');
    await pane(page).getByRole('button', { name: 'Start' }).click();
    await expect(screen(page)).toContainText('Claude Code is ready.');

    await pane(page).getByRole('button', { name: 'Ask about this step' }).click();
    // The reader goes straight on typing, and every key of it is the agent's: o opens nothing.
    await page.keyboard.type('so?');
    await expect(screen(page)).toContainText('About step 2 of 6: so?');
    expect(await page.evaluate(() => window.agentTyped)).toEqual(['About step 2 of 6: ', 's', 'o', '?']);
    expect(await page.evaluate(() => window.openedInEditor)).toEqual([]);
  });

  test('an agent from the config is marked as not restricted', async ({ page }) => {
    await openMain(page);
    await page.keyboard.press('a');
    await pane(page).getByRole('combobox', { name: 'Agent' }).selectOption('mine');
    await expect(pane(page)).toContainText("Docent doesn't restrict it");

    await pane(page).getByRole('button', { name: 'Start' }).click();
    await expect(screen(page)).toContainText('mine is ready.');
    await expect(pane(page)).toContainText('Not restricted by Docent');
  });

  test('⌃` hides the pane without ending the agent, and brings it back with what it said', async ({ page }) => {
    await openMain(page);
    await page.keyboard.press('Control+`');
    await pane(page).getByRole('button', { name: 'Start' }).click();
    await expect(screen(page)).toContainText('Claude Code is ready.');

    await page.keyboard.press('Control+`');
    await expect(pane(page)).toBeHidden();

    // Hidden, the keys are the tour's again.
    await page.keyboard.press('j');
    await expect(currentStep(page)).toContainText('2');

    await page.keyboard.press('a');
    await expect(screen(page)).toContainText('Claude Code is ready.');
    await page.keyboard.type('still here');
    await page.keyboard.press('Enter');
    await expect(screen(page)).toContainText('You said: still here');
    expect(await page.evaluate(() => window.agentsStarted)).toHaveLength(1);
  });

  test('an agent that stops leaves what it said, and can be started again', async ({ page }) => {
    await openMain(page);
    await page.keyboard.press('a');
    await pane(page).getByRole('button', { name: 'Start' }).click();
    await expect(screen(page)).toContainText('Claude Code is ready.');

    await page.keyboard.type('/exit');
    await page.keyboard.press('Enter');
    await expect(screen(page)).toContainText('[Claude Code stopped]');
    await expect(pane(page).getByRole('button', { name: 'Ask about this step' })).toHaveCount(0);

    await pane(page).getByRole('button', { name: 'Start again' }).click();
    await expect(screen(page)).toContainText('Claude Code is ready.');
    await expect(screen(page)).not.toContainText('stopped');
    expect(await page.evaluate(() => window.agentsStarted)).toHaveLength(2);
  });

  test('a tour that changes on disk is flagged on the agent that was given the old one', async ({ page }) => {
    await openMain(page);
    await page.keyboard.press('a');
    await pane(page).getByRole('button', { name: 'Start' }).click();
    await expect(screen(page)).toContainText('Claude Code is ready.');
    await expect(pane(page)).not.toContainText('The tour has changed since');

    await page.evaluate(() => window.docentChanged());
    await expect(pane(page)).toContainText('The tour has changed since');
  });

  test('leaving the tour ends the agent', async ({ page }) => {
    await openMain(page);
    await page.keyboard.press('a');
    await pane(page).getByRole('button', { name: 'Start' }).click();
    await expect(screen(page)).toContainText('Claude Code is ready.');

    await page.getByRole('button', { name: '‹ Tours' }).click();
    await expect(page.locator('.tour').first()).toBeVisible();
    await expect.poll(() => page.evaluate(() => window.agentRunning())).toBe(false);
  });

  test('Copy as context puts the tour on the clipboard, with no agent involved', async ({ page }) => {
    await openMain(page);
    await page.keyboard.press('a');
    await pane(page).getByRole('button', { name: 'Copy as context' }).click();

    await expect(page.getByRole('status')).toContainText('Copied the tour as context');
    const copied = await page.evaluate(() => window.copied);
    expect(copied).toHaveLength(1);
    expect(copied[0]).toContain('# A Docent tour, as context');
    expect(await page.evaluate(() => window.agentsStarted)).toEqual([]);
  });

  test('with no agent installed the pane says where Docent looks, and still copies', async ({ page }) => {
    await page.addInitScript(() => {
      window.docentAgents = [];
    });
    await openMain(page);
    await page.keyboard.press('a');

    await expect(pane(page)).toContainText('No agent found');
    await expect(pane(page).getByRole('button', { name: 'Start' })).toHaveCount(0);
    await expect(pane(page).getByRole('button', { name: 'Copy as context' })).toBeVisible();
  });
});

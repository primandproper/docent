import { expect, test } from '@playwright/test';
import type { Locator, Page } from '@playwright/test';

const TOUR = 'Alerts that watch the API';

// The pulse on a loading card is switched off so a run is the same each time.
test.beforeEach(async ({ page }) => {
  await page.emulateMedia({ reducedMotion: 'reduce', colorScheme: 'light' });
});

async function openAlerts(page: Page): Promise<void> {
  await page.goto('/');
  await page.getByRole('button', { name: new RegExp(TOUR) }).click();
  await expect(page.getByRole('heading', { level: 1, name: TOUR })).toBeVisible();
}

function grafanaCard(page: Page, title: string): Locator {
  return page.locator('.grafana-card').filter({ has: page.locator('.title', { hasText: title }) });
}

test.describe('grafana cards', () => {
  test('a firing alert says so, with what it is about and where it lives', async ({ page }) => {
    await openAlerts(page);

    const card = grafanaCard(page, 'Update latency p99');
    await expect(card).toHaveAttribute('data-state', 'firing');
    await expect(card).toHaveAttribute('data-kind', 'alert');
    await expect(card.locator('.key')).toHaveText('be4x9k2firing');
    await expect(card.locator('.state')).toHaveText('Firing');
    await expect(card.locator('.state')).toHaveClass(/red/);
    await expect(card.locator('.line').first()).toContainText('2 firing, 1 pending');
    await expect(card.locator('.name')).toHaveText('Update latency p99 is high');
    await expect(card.locator('.summary')).toHaveText('p99 update latency is over 800ms');
    await expect(card.locator('.place')).toHaveText('Catalog › items');
    await expect(card.locator('.label')).toHaveText(['severity=page', 'team=catalog']);
    await expect(card.locator('.about')).toHaveText('Pages the catalog team.');
  });

  test('a dashboard that is still there says its name and folder', async ({ page }) => {
    await openAlerts(page);

    const card = grafanaCard(page, 'Items dashboard');
    await expect(card).toHaveAttribute('data-state', 'found');
    await expect(card).toHaveAttribute('data-kind', 'dashboard');
    await expect(card.locator('.state')).toHaveText('Found');
    await expect(card.locator('.name')).toHaveText('Items');
    await expect(card.locator('.place')).toHaveText('Catalog');
  });

  test('the card opens Grafana in the browser: the tour’s own link if it has one, the rule’s page if not', async ({
    page,
  }) => {
    await openAlerts(page);

    await grafanaCard(page, 'Items dashboard').getByRole('button', { name: 'Grafana ↗' }).click();
    await grafanaCard(page, 'Update latency p99').getByRole('button', { name: 'Grafana ↗' }).click();

    expect(await page.evaluate(() => window.openedURLs)).toEqual([
      'https://grafana.example.com/d/abc123/items?var-env=prod',
      'https://grafana.example.com/alerting/grafana/be4x9k2firing/view',
    ]);
  });

  test('a grafana card that names neither is the plain link card it always was', async ({ page }) => {
    await openAlerts(page);

    await expect(page.locator('.grafana-card')).toHaveCount(2);

    const plain = page.locator('.links .link-card');
    await expect(plain).toHaveCount(1);
    await expect(plain).toContainText('Explore the metric');
    await plain.click();
    expect(await page.evaluate(() => window.openedURLs)).toEqual([
      'https://grafana.example.com/a/grafana-metricsdrilldown-app/drilldown?metric=http_request_duration_seconds',
    ]);

    expect(await page.evaluate(() => window.grafanaAsked)).toEqual(['alert be4x9k2firing', 'dashboard abc123']);
  });

  test('each state a rule can be in is told apart', async ({ page }) => {
    await openAlerts(page);
    await page.keyboard.press('j');

    await expect(grafanaCard(page, 'Invalidation backlog')).toHaveAttribute('data-state', 'normal');
    await expect(grafanaCard(page, 'Invalidation backlog').locator('.state')).toHaveClass(/green/);
    await expect(grafanaCard(page, 'Cache hit rate')).toHaveAttribute('data-state', 'pending');
    await expect(grafanaCard(page, 'Cache hit rate').locator('.state')).toHaveClass(/amber/);
    await expect(grafanaCard(page, 'Cache hit rate').locator('.summary')).toHaveText(
      'Hit rate under 80% for five minutes',
    );

    await page.keyboard.press('j');

    await expect(grafanaCard(page, 'Worker heartbeat').locator('.state')).toHaveText('No data');
    await expect(grafanaCard(page, 'Queue depth').locator('.state')).toHaveText('Error');
    await expect(grafanaCard(page, 'Queue depth').locator('.summary')).toContainText('datasource not found');
    await expect(grafanaCard(page, 'Nightly rebuild').locator('.state')).toHaveText('Paused');
    await expect(grafanaCard(page, 'Nightly rebuild').locator('.state')).toHaveClass(/muted/);
  });

  test('a rule or dashboard that is gone, or that Grafana won’t answer about, never breaks the step', async ({
    page,
  }) => {
    await openAlerts(page);
    await page.keyboard.press('j');
    await page.keyboard.press('j');
    await page.keyboard.press('j');

    const rule = grafanaCard(page, 'Old latency rule');
    await expect(rule).toHaveAttribute('data-state', 'not-found');
    await expect(rule.locator('.banner')).toContainText('Grafana has no alert rule with this UID');

    const board = grafanaCard(page, 'Old dashboard');
    await expect(board).toHaveAttribute('data-state', 'not-found');
    await expect(board.locator('.banner')).toContainText('Grafana has no dashboard with this UID');
    // With no page of its own to go to, and none from the tour, there is nowhere to send the reader.
    await expect(board.getByRole('button', { name: 'Grafana ↗' })).toBeHidden();

    const throttled = grafanaCard(page, 'Throttled rule');
    await expect(throttled).toHaveAttribute('data-state', 'unavailable');
    await expect(throttled.locator('.banner')).toContainText('Grafana is rate limiting');

    await expect(page.getByRole('heading', { level: 2, name: 'Things that have gone' })).toBeVisible();
  });

  test('⌘R asks Grafana afresh; moving between steps does not', async ({ page }) => {
    await openAlerts(page);
    await expect(grafanaCard(page, 'Update latency p99')).toHaveAttribute('data-state', 'firing');
    expect(await page.evaluate(() => window.grafanaAsked)).toEqual(['alert be4x9k2firing', 'dashboard abc123']);

    await page.keyboard.press('Meta+r');
    await expect.poll(() => page.evaluate(() => window.grafanaAsked)).toContain('alert be4x9k2firing (fresh)');
    await expect.poll(() => page.evaluate(() => window.grafanaAsked)).toContain('dashboard abc123 (fresh)');

    await page.evaluate(() => (window.grafanaAsked = []));
    await page.keyboard.press('j');
    await expect(grafanaCard(page, 'Cache hit rate')).toHaveAttribute('data-state', 'pending');
    expect(await page.evaluate(() => window.grafanaAsked)).toEqual(['alert df6z1m4normal', 'alert ce5y0l3pending']);
  });

  test('with no token the card says what would turn its status on', async ({ page }) => {
    await page.goto('/');
    await page.evaluate(async () => {
      const fixture = (await (await fetch('/fixture.json')).json()) as NonNullable<typeof window.docentFixture>;
      for (const statuses of Object.values(fixture.grafana)) {
        for (const [key, status] of Object.entries(statuses)) {
          statuses[key] = {
            ...status,
            state: 'no-token',
            reason: 'Run `docent integrations set grafana`, or set DOCENT_GRAFANA_TOKEN, to see this alert’s status',
            title: '',
            labels: [],
          };
        }
      }
      window.docentFixture = fixture;
    });
    await page.getByRole('button', { name: new RegExp(TOUR) }).click();
    await expect(page.getByRole('heading', { level: 1, name: TOUR })).toBeVisible();

    const card = grafanaCard(page, 'Update latency p99');
    await expect(card).toHaveAttribute('data-state', 'no-token');
    await expect(card.locator('.banner')).toContainText('docent integrations set grafana');
    await expect(card.locator('.panel')).toHaveCount(0);
  });

  test('with no token and no host a grafana card is a plain card, and nothing is asked', async ({ page }) => {
    await page.goto('/');
    await page.evaluate(async () => {
      const fixture = (await (await fetch('/fixture.json')).json()) as NonNullable<typeof window.docentFixture>;
      for (const view of [...Object.values(fixture.views), ...Object.values(fixture.picked).map((p) => p.view)]) {
        view.grafanaStatus = false;
      }
      window.docentFixture = fixture;
    });
    await page.getByRole('button', { name: new RegExp(TOUR) }).click();
    await expect(page.getByRole('heading', { level: 1, name: TOUR })).toBeVisible();

    await expect(page.locator('.grafana-card')).toHaveCount(0);

    const cards = page.locator('.links .link-card');
    await expect(cards).toHaveCount(3);
    // A card with no link of its own still says which rule it means, and has nowhere to go.
    await expect(cards.nth(0).locator('.where')).toHaveText('be4x9k2firing');
    await expect(cards.nth(0)).toBeDisabled();
    // One with a link of its own is the link it always was.
    await expect(cards.nth(1)).toBeEnabled();

    expect(await page.evaluate(() => window.grafanaAsked)).toEqual([]);
  });
});

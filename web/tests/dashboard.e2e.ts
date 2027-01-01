import { test, expect } from '@playwright/test';
import AxeBuilder from '@axe-core/playwright';
import { Client } from 'pg';
import { mkdirSync, writeFileSync } from 'node:fs';

const token = 'loom-browser-test-token';
const dsn = 'postgres://loom:loom@127.0.0.1:15432/loomdev?sslmode=disable';

async function traffic(): Promise<void> {
  const client = new Client({ connectionString: dsn });
  await client.connect();
  try {
    for (let i = 0; i < 25; i++) {
      await client.query('SELECT $1::text FROM pg_sleep(0.001)', ['private-browser-sentinel']);
    }
    await client.query('SELECT $1::text FROM pg_sleep(0.09)', ['private-browser-sentinel']);
    for (let i = 0; i < 50; i++) {
      await client.query('SELECT $1::integer AS burst_value', [i]);
    }
  } finally {
    await client.end();
  }
}

async function execute(sql: string, count = 1): Promise<void> {
  const client = new Client({ connectionString: dsn });
  await client.connect();
  try {
    for (let i = 0; i < count; i++) {
      await client.query(sql);
    }
  } finally {
    await client.end();
  }
}

test('sign-in page fits without scrolling on desktop and mobile', async ({ page }) => {
  for (const viewport of [
    { width: 1280, height: 720 },
    { width: 390, height: 844 },
    { width: 360, height: 640 },
  ]) {
    await page.setViewportSize(viewport);
    await page.goto('/');
    await expect(page.getByRole('heading', { name: 'Connect to Loom' })).toBeVisible();
    const fits = await page.evaluate(
      () =>
        document.documentElement.scrollWidth <= window.innerWidth &&
        document.documentElement.scrollHeight <= window.innerHeight
    );
    expect(fits).toBe(true);
  }
});

test('real Loom dashboard: auth, empty state, live data, inspection, themes and mobile', async ({
  page,
}) => {
  const frames: string[] = [];
  page.on('websocket', (socket) =>
    socket.on('framereceived', (event) => frames.push(event.payload.toString()))
  );

  const errors: string[] = [];
  page.on('pageerror', (error) => errors.push(error.message));
  const external: string[] = [];
  page.on('request', (request) => {
    const allowed =
      request.url().startsWith('http://127.0.0.1:18080') ||
      request.url().startsWith('ws://127.0.0.1:18080');
    if (!allowed) {
      external.push(request.url());
    }
  });

  await page.goto('/');
  await expect(page.getByRole('heading', { name: 'Connect to Loom' })).toBeVisible();
  await page.getByLabel('Admin access token', { exact: true }).fill('wrong-token');
  await page.getByRole('button', { name: 'Open dashboard' }).click();
  await expect(page.getByRole('alert')).toHaveText('Your access token was not accepted.');

  await page.getByLabel('Admin access token', { exact: true }).fill(token);
  await page.getByRole('button', { name: 'Open dashboard' }).click();
  await expect(page.getByRole('heading', { name: 'Overview', exact: true })).toBeVisible();
  await expect(page.locator('.app-shell .brand-wordmark.brand-on-dark')).toBeVisible();
  expect(
    await page
      .locator('.app-shell .brand-wordmark.brand-on-dark')
      .evaluate((image: HTMLImageElement) => image.complete && image.naturalWidth > 0)
  ).toBe(true);
  await expect(page.getByText('Ready when your queries are')).toBeVisible();
  expect(
    await page.evaluate(
      () =>
        Object.values(localStorage).some((value) => value.includes('loom-browser-test-token')) ||
        Object.values(sessionStorage).some((value) => value.includes('loom-browser-test-token'))
    )
  ).toBe(false);

  await traffic();
  await expect(page.getByText('SELECT', { exact: true }).first()).toBeVisible();
  await expect(page.getByText('76 queries since start')).toBeVisible();
  await page.screenshot({ path: '/tmp/loom-phase12-overview-dark.png', fullPage: true });

  await page.getByRole('link', { name: 'View all queries' }).click();
  await expect(page.getByRole('heading', { name: 'Queries', exact: true })).toBeVisible();
  await page.getByRole('button', { name: /^Slow/ }).click();
  await expect(page.getByText('Anomalous', { exact: true }).last()).toBeVisible();

  await page
    .getByRole('button', { name: /^SELECT/ })
    .first()
    .click();
  await expect(page.getByRole('dialog', { name: 'Execution details' })).toBeVisible();
  await expect(page.getByRole('heading', { name: 'Latency breakdown' })).toBeVisible();
  await expect(page.getByText('private-browser-sentinel')).toHaveCount(0);
  await page.keyboard.press('Escape');

  await page.getByRole('button', { name: /^All queries/ }).click();
  await page
    .getByRole('textbox', { name: 'Search query fingerprints' })
    .fill('no-such-fingerprint');
  await expect(page.getByText('No matching queries')).toBeVisible();
  await page.getByRole('button', { name: 'Clear search' }).click();

  // A burst keeps the rolling buffer bounded and virtualizes the DOM rows.
  await execute('SELECT 42 AS high_volume_marker', 1500);
  await expect(page.getByRole('table', { name: 'Live query executions' })).toHaveAttribute(
    'aria-rowcount',
    '1001'
  );
  expect(await page.locator('.virtual-table tbody tr[aria-rowindex]').count()).toBeLessThan(25);

  await page.getByRole('button', { name: 'Pause feed' }).click();
  await execute('SELECT 1 AS paused_marker');
  await expect.poll(() => frames.some((frame) => frame.includes('paused_marker'))).toBe(true);
  await expect(page.getByText(/paused_marker/)).toHaveCount(0);
  await page.getByRole('button', { name: 'Resume feed' }).click();
  await expect(page.getByText(/paused_marker/)).toBeVisible();

  await page.locator('.virtual-scroll').evaluate((element) => (element.scrollTop = 320));
  await expect(page.getByRole('button', { name: 'Resume feed' })).toBeVisible();
  await page.getByRole('button', { name: 'Resume feed' }).click();
  await expect
    .poll(() => page.locator('.virtual-scroll').evaluate((element) => element.scrollTop))
    .toBe(0);

  await page.screenshot({ path: '/tmp/loom-phase12-live-queries.png', fullPage: true });
  const liveAxe = await new AxeBuilder({ page })
    .withTags(['wcag2a', 'wcag2aa', 'wcag21aa', 'wcag22aa'])
    .analyze();
  expect(liveAxe.violations).toEqual([]);

  await page.getByRole('link', { name: 'Backends', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'primary', exact: true })).toBeVisible();
  await page.getByRole('link', { name: 'Overview', exact: true }).click();

  const dark = await new AxeBuilder({ page })
    .withTags(['wcag2a', 'wcag2aa', 'wcag21aa', 'wcag22aa'])
    .analyze();
  expect(dark.violations).toEqual([]);

  await page.getByRole('button', { name: 'Switch to light theme' }).click();
  await expect(page.locator('html')).toHaveAttribute('data-theme', 'light');
  await expect(page.locator('.app-shell .brand-wordmark.brand-on-light')).toBeVisible();
  const light = await new AxeBuilder({ page })
    .withTags(['wcag2a', 'wcag2aa', 'wcag21aa', 'wcag22aa'])
    .analyze();
  expect(light.violations).toEqual([]);
  await page.screenshot({ path: '/tmp/loom-phase12-overview-light.png', fullPage: true });

  await page.setViewportSize({ width: 390, height: 844 });
  await expect
    .poll(() => page.evaluate(() => document.documentElement.scrollWidth))
    .toBeLessThanOrEqual(390);
  await expect(page.getByRole('heading', { name: 'Overview', exact: true })).toBeVisible();
  await page.setViewportSize({ width: 1440, height: 1050 });
  await page.getByRole('button', { name: 'Switch to dark theme' }).click();

  // Restart the proxy and verify reconnect, cursor reset and the restart notice.
  await page.getByRole('link', { name: 'Queries', exact: true }).click();
  mkdirSync('test-results', { recursive: true });
  writeFileSync('test-results/.restart-loom', 'restart');
  await expect(page.getByText('Reconnecting', { exact: true })).toBeVisible();
  await expect(page.getByText('Live feed', { exact: true })).toBeVisible();
  await expect(
    page.getByText('Loom restarted. The feed resumed from retained history.')
  ).toBeVisible();
  await execute('SELECT 1 AS resumed_marker');
  await expect(page.getByText(/resumed_marker/)).toBeVisible();
  expect(frames.join('')).not.toContain('private-browser-sentinel');

  await page.getByRole('button', { name: 'Open help and keyboard shortcuts' }).click();
  await expect(page.getByRole('dialog')).toBeVisible();
  await page.route('**/api/v1/overview', (route) =>
    route.fulfill({
      status: 401,
      contentType: 'application/json',
      body: '{"error":"unauthorized"}',
    })
  );
  await expect(page.getByRole('heading', { name: 'Connect to Loom' })).toBeVisible();
  await expect(page.getByRole('dialog')).toHaveCount(0);
  await page.unroute('**/api/v1/overview');

  await page.getByLabel('Admin access token', { exact: true }).fill(token);
  await page.getByRole('button', { name: 'Open dashboard' }).click();
  await expect(page.getByRole('heading', { name: 'Queries', exact: true })).toBeVisible();
  await page.getByRole('button', { name: 'Sign out', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'Connect to Loom' })).toBeVisible();
  expect(errors).toEqual([]);
  expect(external).toEqual([]);
});

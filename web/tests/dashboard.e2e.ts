import { test, expect } from '@playwright/test';
import AxeBuilder from '@axe-core/playwright';
import { Client } from 'pg';

const token = 'loom-browser-test-token';
async function traffic() {
  const client = new Client({
    connectionString: 'postgres://loom@127.0.0.1:15432/loomdev?sslmode=disable',
  });
  await client.connect();
  try {
    for (let i = 0; i < 25; i++)
      await client.query('SELECT $1::text FROM pg_sleep(0.001)', ['private-browser-sentinel']);
    await client.query('SELECT $1::text FROM pg_sleep(0.09)', ['private-browser-sentinel']);
    for (let i = 0; i < 50; i++) await client.query('SELECT $1::integer AS burst_value', [i]);
  } finally {
    await client.end();
  }
}

test('real Loom dashboard: auth, empty state, live data, inspection, themes and mobile', async ({
  page,
}) => {
  const errors: string[] = [];
  page.on('pageerror', (error) => errors.push(error.message));
  const external: string[] = [];
  page.on('request', (request) => {
    if (
      !request.url().startsWith('http://127.0.0.1:18080') &&
      !request.url().startsWith('ws://127.0.0.1:18080')
    )
      external.push(request.url());
  });
  await page.goto('/');
  await expect(page.getByRole('heading', { name: 'Connect to Loom' })).toBeVisible();
  await page.getByLabel('Admin access token', { exact: true }).fill('wrong-token');
  await page.getByRole('button', { name: 'Open dashboard' }).click();
  await expect(page.getByRole('alert')).toHaveText('Your access token was not accepted.');
  await page.getByLabel('Admin access token', { exact: true }).fill(token);
  await page.getByRole('button', { name: 'Open dashboard' }).click();
  await expect(page.getByRole('heading', { name: 'Overview', exact: true })).toBeVisible();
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
  await page.getByRole('link', { name: 'Backends', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'primary', exact: true })).toBeVisible();
  await page.getByRole('link', { name: 'Overview', exact: true }).click();
  const dark = await new AxeBuilder({ page })
    .withTags(['wcag2a', 'wcag2aa', 'wcag21aa', 'wcag22aa'])
    .analyze();
  expect(dark.violations).toEqual([]);
  await page.getByRole('button', { name: 'Switch to light theme' }).click();
  await expect(page.locator('html')).toHaveAttribute('data-theme', 'light');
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
  await page.getByRole('button', { name: 'Sign out', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'Connect to Loom' })).toBeVisible();
  expect(errors).toEqual([]);
  expect(external).toEqual([]);
});

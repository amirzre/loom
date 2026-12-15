import { it, expect, vi, afterEach } from 'vitest';
import { get } from 'svelte/store';
import { ApiClient } from '../api/client';
import { createDashboardStore } from './dashboard';
import { overview } from '../../../tests/fixtures';
afterEach(() => vi.useRealTimers());
it('derives real interval QPS, resets on restart, and stops polling', async () => {
  vi.useFakeTimers();
  let current = { ...overview };
  const fetcher = vi
    .fn<typeof fetch>()
    .mockImplementation(
      async (path) => new Response(JSON.stringify(String(path).includes('overview') ? current : []))
    );
  const store = createDashboardStore(new ApiClient(fetcher));
  const stop = store.start(vi.fn());
  await vi.advanceTimersByTimeAsync(0);
  expect(get(store).samples[0].qps).toBeNull();
  current = { ...current, uptime_seconds: 3, total_queries: 10 };
  await vi.advanceTimersByTimeAsync(2000);
  expect(get(store).samples.at(-1)?.qps).toBe(5);
  current = { ...overview, instance_id: 'restarted' };
  await vi.advanceTimersByTimeAsync(2000);
  expect(get(store).samples).toHaveLength(1);
  expect(get(store).samples[0].qps).toBeNull();
  stop();
  const calls = fetcher.mock.calls.length;
  await vi.advanceTimersByTimeAsync(10000);
  expect(fetcher).toHaveBeenCalledTimes(calls);
});
it('surfaces network errors and clears session on unauthorized responses', async () => {
  vi.useFakeTimers();
  let status = 503;
  const fetcher = vi
    .fn<typeof fetch>()
    .mockImplementation(async () => new Response('{}', { status }));
  const onUnauthorized = vi.fn();
  const store = createDashboardStore(new ApiClient(fetcher));
  store.start(onUnauthorized);
  await vi.advanceTimersByTimeAsync(0);
  expect(get(store).status).toBe('reconnecting');
  status = 401;
  await vi.advanceTimersByTimeAsync(2000);
  expect(onUnauthorized).toHaveBeenCalledOnce();
  expect(get(store).overview).toBeNull();
  store.stop();
});

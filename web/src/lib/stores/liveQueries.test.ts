import { afterEach, it, expect, vi } from 'vitest';
import { get } from 'svelte/store';
import { ApiClient } from '../api/client';
import { createLiveQueries } from './liveQueries';
import { overview, query } from '../../../tests/fixtures';
import type { QueryFrame } from '../api/types';

class FakeSocket {
  onopen: ((event: Event) => void) | null = null;
  onmessage: ((event: MessageEvent) => void) | null = null;
  onclose: ((event: CloseEvent) => void) | null = null;
  onerror: ((event: Event) => void) | null = null;
  close = vi.fn(() => this.disconnect());

  open(): void {
    this.onopen?.(new Event('open'));
  }

  frame(frame: QueryFrame): void {
    this.onmessage?.(new MessageEvent('message', { data: JSON.stringify(frame) }));
  }

  disconnect(): void {
    this.onclose?.(new CloseEvent('close'));
  }
}

afterEach(() => vi.useRealTimers());

async function fixture() {
  vi.useFakeTimers();
  let status = 200;
  const sockets: FakeSocket[] = [];
  const urls: string[] = [];
  const protocols: string[][] = [];

  const fetcher = vi
    .fn<typeof fetch>()
    .mockImplementation(async () => new Response(JSON.stringify(overview), { status }));
  const client = new ApiClient(fetcher, (url, requested) => {
    urls.push(url);
    protocols.push(requested);
    const socket = new FakeSocket();
    sockets.push(socket);
    return socket as unknown as WebSocket;
  });
  await client.signIn('private-test-token');

  const expired = vi.fn();
  const store = createLiveQueries(client);
  store.start(expired);
  await vi.advanceTimersByTimeAsync(0);

  return {
    store,
    sockets,
    urls,
    protocols,
    expired,
    fetcher,
    setStatus: (next: number) => (status = next),
  };
}

const frame = (
  cursor: string,
  ids: string[],
  reset = false,
  instance = 'instance'
): QueryFrame => ({
  type: 'queries',
  instance_id: instance,
  cursor,
  reset,
  dropped: 0,
  queries: ids.map((sequence) => ({ ...query, sequence })),
});

it('uses header protocols, preserves sequence cursors and deduplicates replays', async () => {
  const fixtureState = await fixture();
  const socket = fixtureState.sockets[0];
  socket.open();
  socket.frame(frame('2', ['1', '2'], true));
  socket.frame(frame('3', ['2', '3']));
  expect(get(fixtureState.store).queries.map((entry) => entry.sequence)).toEqual(['3', '2', '1']);
  expect(fixtureState.urls[0]).not.toContain('private-test-token');
  expect(fixtureState.protocols[0]).toEqual([
    'loom.queries.v1',
    `loom.bearer.${btoa('private-test-token').replace(/=+$/, '')}`,
  ]);

  socket.disconnect();
  expect(get(fixtureState.store).status).toBe('reconnecting');
  await vi.advanceTimersByTimeAsync(499);
  expect(fixtureState.sockets).toHaveLength(1);
  await vi.advanceTimersByTimeAsync(1);
  expect(fixtureState.sockets).toHaveLength(2);
  expect(new URL(fixtureState.urls[1]).searchParams.get('after')).toBe('3');
  expect(new URL(fixtureState.urls[1]).searchParams.get('instance')).toBe('instance');

  fixtureState.sockets[1].frame(frame('9007199254740993', ['9007199254740993']));
  fixtureState.sockets[1].disconnect();
  await vi.advanceTimersByTimeAsync(500);
  expect(new URL(fixtureState.urls[2]).searchParams.get('after')).toBe('9007199254740993');
  fixtureState.store.stop();
});

it('caps the rolling buffer, reports gaps, and resets on a new instance', async () => {
  const fixtureState = await fixture();
  const socket = fixtureState.sockets[0];
  socket.open();
  for (let start = 0; start < 1200; start += 100) {
    socket.frame(
      frame(
        String(start + 100),
        Array.from({ length: 100 }, (_, index) => String(start + index + 1)),
        start === 0
      )
    );
  }
  expect(get(fixtureState.store).queries).toHaveLength(1000);
  expect(get(fixtureState.store).queries[0].sequence).toBe('1200');
  expect(get(fixtureState.store).queries.at(-1)?.sequence).toBe('201');

  socket.frame({ ...frame('1201', ['1201']), dropped: 8 });
  expect(get(fixtureState.store).dropped).toBe(8);

  socket.frame(frame('1', ['1'], true, 'restarted'));
  expect(get(fixtureState.store).queries).toHaveLength(1);
  expect(get(fixtureState.store).notice).toContain('Loom restarted');
  expect(get(fixtureState.store).dropped).toBe(0);
  fixtureState.store.stop();
});

it('backs off failed reconnects and clears revoked credentials', async () => {
  const fixtureState = await fixture();
  fixtureState.sockets[0].disconnect();
  await vi.advanceTimersByTimeAsync(500);
  fixtureState.sockets[1].disconnect();
  await vi.advanceTimersByTimeAsync(999);
  expect(fixtureState.sockets).toHaveLength(2);
  await vi.advanceTimersByTimeAsync(1);
  expect(fixtureState.sockets).toHaveLength(3);

  fixtureState.setStatus(401);
  fixtureState.sockets[2].disconnect();
  await vi.advanceTimersByTimeAsync(2000);
  expect(fixtureState.expired).toHaveBeenCalledOnce();
  expect(get(fixtureState.store).status).toBe('disconnected');

  const count = fixtureState.sockets.length;
  await vi.advanceTimersByTimeAsync(60000);
  expect(fixtureState.sockets).toHaveLength(count);
  fixtureState.store.stop();
});

it('stops stale sockets, timers and callbacks after sign-out', async () => {
  const fixtureState = await fixture();
  const socket = fixtureState.sockets[0];
  socket.open();
  socket.frame(frame('1', ['1'], true));
  fixtureState.store.stop();
  expect(socket.close).toHaveBeenCalledOnce();
  await vi.advanceTimersByTimeAsync(60000);
  expect(fixtureState.sockets).toHaveLength(1);
  expect(get(fixtureState.store).queries).toHaveLength(0);
});

it('retires a stale socket before reconnecting so late close events cannot open duplicates', async () => {
  const fixtureState = await fixture();
  const old = fixtureState.sockets[0];
  old.open();
  old.frame(frame('1', ['1'], true));
  // A blackholed connection need not dispatch close immediately.
  old.close = vi.fn();
  await vi.advanceTimersByTimeAsync(12000);
  expect(get(fixtureState.store).status).toBe('reconnecting');
  expect(old.close).toHaveBeenCalledOnce();
  await vi.advanceTimersByTimeAsync(500);
  expect(fixtureState.sockets).toHaveLength(2);
  old.disconnect();
  await vi.advanceTimersByTimeAsync(1000);
  expect(fixtureState.sockets).toHaveLength(2);
  fixtureState.store.stop();
  await vi.advanceTimersByTimeAsync(60000);
  expect(fixtureState.sockets).toHaveLength(2);
});

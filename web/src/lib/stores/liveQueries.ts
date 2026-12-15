import { writable } from 'svelte/store';
import { api, ApiClient, ApiError } from '../api/client';
import type { Query, QueryFrame, StreamStatus } from '../api/types';

/** Maximum number of queries kept in the browser's rolling window. */
const MAX_QUERIES = 1000;

/** Maximum accepted WebSocket frame payload size in characters. */
const MAX_FRAME_LENGTH = 524288;

/** First reconnect delay in milliseconds; doubles up to thirty seconds. */
const INITIAL_RETRY_MS = 500;

/** Reconnect backoff ceiling in milliseconds. */
const MAX_RETRY_MS = 30000;

/** Interval between stale-socket watchdog checks. */
const WATCHDOG_INTERVAL_MS = 4000;

/** A connection that has not delivered a frame for this long is retired. */
const STALE_FRAME_MS = 10000;

/** Reactive state for the live query feed. */
export interface QueryStreamState {
  /** Newest-first bounded query buffer. */
  queries: Query[];
  /** Current WebSocket connection state. */
  status: StreamStatus;
  /** Number of records overwritten before this reader could see them. */
  dropped: number;
  /** Optional notice shown after a Loom instance restart. */
  notice: string | null;
}

function initialState(): QueryStreamState {
  return {
    queries: [],
    status: 'disconnected',
    dropped: 0,
    notice: null,
  };
}

/** Validates an untrusted WebSocket frame before updating the store. */
function validFrame(value: unknown): value is QueryFrame {
  if (!value || typeof value !== 'object') {
    return false;
  }

  const frame = value as Partial<QueryFrame>;
  return (
    frame.type === 'queries' &&
    typeof frame.instance_id === 'string' &&
    frame.instance_id.length <= 32 &&
    typeof frame.cursor === 'string' &&
    /^\d{1,20}$/.test(frame.cursor) &&
    typeof frame.reset === 'boolean' &&
    Number.isSafeInteger(frame.dropped) &&
    frame.dropped! >= 0 &&
    Array.isArray(frame.queries) &&
    frame.queries.length <= 128 &&
    frame.queries.every(
      (query) =>
        query &&
        typeof query.sequence === 'string' &&
        /^\d{1,20}$/.test(query.sequence) &&
        query.fingerprint &&
        typeof query.fingerprint.text === 'string' &&
        typeof query.fingerprint.hash === 'string' &&
        typeof query.timestamp === 'string'
    )
  );
}

/**
 * Creates a reconnecting live query store. It keeps a bounded newest-first
 * buffer, resumes from sequence cursors after disconnects, and clears session
 * state when an authenticated probe reports that the token was revoked.
 */
export function createLiveQueries(client: ApiClient) {
  const { subscribe, set, update } = writable<QueryStreamState>(initialState());

  let socket: WebSocket | undefined;
  let retry: ReturnType<typeof setTimeout> | undefined;
  let watchdog: ReturnType<typeof setInterval> | undefined;
  let controller: AbortController | undefined;
  let generation = 0;
  let cursor = '0';
  let instance = '';
  let attempt = 0;
  let lastFrame = 0;

  function closeSocket(): void {
    const active = socket;
    socket = undefined;
    if (active) {
      active.onopen = null;
      active.onmessage = null;
      active.onclose = null;
      active.onerror = null;
      active.close();
    }
  }

  function stop(): void {
    generation++;
    clearTimeout(retry);
    clearInterval(watchdog);
    controller?.abort();
    closeSocket();
    cursor = '0';
    instance = '';
    attempt = 0;
    set(initialState());
  }

  function schedule(current: number, onUnauthorized: () => void): void {
    if (current !== generation) {
      return;
    }

    clearTimeout(retry);
    clearInterval(watchdog);
    // Detach the previous generation before closing it. A late close event must
    // not schedule a second connection while credential revalidation runs.
    closeSocket();
    update((state) => ({ ...state, status: 'reconnecting' }));

    const delay = Math.min(INITIAL_RETRY_MS * 2 ** Math.min(attempt++, 6), MAX_RETRY_MS);
    retry = setTimeout(() => void connect(current, onUnauthorized), delay);
  }

  async function connect(current: number, onUnauthorized: () => void): Promise<void> {
    if (current !== generation) {
      return;
    }

    update((state) => ({ ...state, status: instance ? 'reconnecting' : 'connecting' }));
    try {
      // Browsers do not expose the status of failed WebSocket handshakes. A
      // bounded authenticated read distinguishes revoked credentials from
      // ordinary network failures.
      await client.overview(controller!.signal);
      if (current !== generation) {
        return;
      }

      const active = client.openQueryStream(cursor, instance);
      socket = active;
      lastFrame = Date.now();

      active.onopen = () => {
        if (current === generation && socket === active) {
          update((state) => ({ ...state, status: 'connected' }));
        }
      };

      active.onmessage = (event: MessageEvent) => {
        if (current !== generation || socket !== active) {
          return;
        }

        let frame: QueryFrame;
        try {
          if (typeof event.data !== 'string' || event.data.length > MAX_FRAME_LENGTH) {
            throw new Error('invalid frame');
          }
          const parsed: unknown = JSON.parse(event.data);
          if (!validFrame(parsed)) {
            throw new Error('invalid frame');
          }
          frame = parsed;
        } catch {
          active.close(1002, 'Invalid stream frame');
          return;
        }

        const reset = frame.reset || frame.instance_id !== instance;
        if (!reset && BigInt(frame.cursor) < BigInt(cursor)) {
          return;
        }

        const restarted = instance !== '' && frame.instance_id !== instance;
        instance = frame.instance_id;
        cursor = frame.cursor;
        lastFrame = Date.now();
        attempt = 0;

        update((state) => {
          const previousQueries = reset ? [] : state.queries;
          const seen = new Set(previousQueries.map((query) => query.sequence));
          const incoming = frame.queries.filter((query) => !seen.has(query.sequence));
          return {
            queries: [...incoming.reverse(), ...previousQueries].slice(0, MAX_QUERIES),
            status: 'connected',
            dropped: (reset ? 0 : state.dropped) + frame.dropped,
            notice: restarted
              ? 'Loom restarted. The feed resumed from retained history.'
              : state.notice,
          };
        });
      };

      active.onclose = () => {
        if (current === generation && socket === active) {
          schedule(current, onUnauthorized);
        }
      };

      active.onerror = () => {
        // A close event follows errors; the reconnect path handles it.
      };

      watchdog = setInterval(() => {
        if (
          current === generation &&
          socket === active &&
          Date.now() - lastFrame > STALE_FRAME_MS
        ) {
          schedule(current, onUnauthorized);
        }
      }, WATCHDOG_INTERVAL_MS);
    } catch (error) {
      if (current !== generation) {
        return;
      }
      if (error instanceof ApiError && error.status === 401) {
        stop();
        client.clear();
        onUnauthorized();
        return;
      }
      schedule(current, onUnauthorized);
    }
  }

  function start(onUnauthorized: () => void): () => void {
    stop();

    const current = generation;
    controller = new AbortController();
    void connect(current, onUnauthorized);
    return stop;
  }

  return { subscribe, start, stop };
}

/** Shared store wired to the in-memory API client. */
export const liveQueries = createLiveQueries(api);

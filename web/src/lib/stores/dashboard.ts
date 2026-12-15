import { writable } from 'svelte/store';
import { api, ApiClient, ApiError } from '../api/client';
import type { Overview, Query, Sample } from '../api/types';

/** How often the dashboard polls the admin API while visible. */
const POLL_INTERVAL_MS = 2000;

/** Maximum number of chart points retained in memory. */
const MAX_SAMPLES = 1800;

/** Reactive view state rendered by the dashboard shell and routes. */
export interface DashboardState {
  overview: Overview | null;
  queries: Query[];
  samples: Sample[];
  status: 'loading' | 'connected' | 'reconnecting';
  updatedAt: number | null;
  error: string | null;
}

function initialState(): DashboardState {
  return {
    overview: null,
    queries: [],
    samples: [],
    status: 'loading',
    updatedAt: null,
    error: null,
  };
}

/**
 * Creates a poll-driven dashboard store. It computes QPS from consecutive
 * snapshots, resets chart history on instance restart, and stops cleanly on
 * sign-out or unauthorized responses.
 */
export function createDashboardStore(client: ApiClient) {
  const { subscribe, set, update } = writable<DashboardState>(initialState());

  let controller: AbortController | undefined;
  let timer: ReturnType<typeof setTimeout> | undefined;
  let previous: Overview | null = null;
  let generation = 0;

  function stop(): void {
    generation++;
    controller?.abort();
    clearTimeout(timer);
    previous = null;
    set(initialState());
  }

  function start(onUnauthorized: () => void): () => void {
    stop();

    const current = generation;
    controller = new AbortController();

    async function poll(): Promise<void> {
      try {
        const [overview, queries] = await Promise.all([
          client.overview(controller!.signal),
          client.recent(controller!.signal),
        ]);
        if (current !== generation) {
          return;
        }

        const sameInstance = previous?.instance_id === overview.instance_id;
        const elapsed = sameInstance ? overview.uptime_seconds - previous!.uptime_seconds : 0;
        const qps =
          elapsed > 0 && overview.total_queries >= previous!.total_queries
            ? (overview.total_queries - previous!.total_queries) / elapsed
            : null;
        const now = Date.now();

        update((state) => ({
          overview,
          queries,
          status: 'connected',
          updatedAt: now,
          error: null,
          samples: [
            ...(sameInstance ? state.samples : []),
            {
              timestamp: now,
              qps,
              p95: overview.backend_samples ? overview.backend_p95_ms : null,
              clients: overview.active_clients,
            },
          ].slice(-MAX_SAMPLES),
        }));
        previous = overview;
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
        update((state) => ({
          ...state,
          status: 'reconnecting',
          error:
            'Connection interrupted. Retrying automatically; displayed data may be out of date.',
        }));
      }

      if (current === generation) {
        timer = setTimeout(poll, POLL_INTERVAL_MS);
      }
    }

    void poll();
    return stop;
  }

  return { subscribe, start, stop };
}

/** Shared store wired to the in-memory API client. */
export const dashboard = createDashboardStore(api);

/** Normalized query shape returned by the admin API. Literal values are removed. */
export interface Fingerprint {
  hash: string;
  text: string;
  valid: boolean;
  truncated: boolean;
}

/** One completed query observation, including its timing and classification. */
export interface Query {
  /** Monotonic sequence assigned by the live stream; absent in REST responses. */
  sequence?: string;
  cache_hit: boolean;
  cache_miss: boolean;
  timestamp: string;
  fingerprint: Fingerprint;
  duration_ms: number;
  queue_ms: number;
  backend_ms: number;
  client_ms: number;
  rows: number;
  session_id: string;
  backend: string;
  backend_id: string;
  failed: boolean;
  slow: boolean;
  anomalous: boolean;
  baseline_samples: number;
  baseline_p50_ms: number;
  baseline_p95_ms: number;
}

/** Snapshot of one connection pool and its target health. */
export interface Pool {
  name: string;
  role: 'primary' | 'replica';
  max_size: number;
  established: number;
  idle: number;
  in_use: number;
  checking: number;
  closing: number;
  reservations: number;
  waiters: number;
  closed: boolean;
  available: boolean;
  last_success: string;
  last_failure: string;
  recovery_successes: number;
}

/** Aggregate payload backing the dashboard Overview and Backends pages. */
export interface Overview {
  instance_id: string;
  version: string;
  running: boolean;
  active_clients: number;
  uptime_seconds: number;
  pooling_enabled: boolean;
  total_queries: number;
  slow_queries: number;
  anomalous_queries: number;
  failed_queries: number;
  cache_hits: number;
  retained_queries: number;
  backend_samples: number;
  backend_p50_ms: number;
  backend_p95_ms: number;
  queue_mean_ms: number;
  client_mean_ms: number;
  pools: Pool[];
}

/** One dashboard poll used to draw traffic and latency charts. */
export interface Sample {
  timestamp: number;
  qps: number | null;
  p95: number | null;
  clients: number;
}

/** One live WebSocket frame containing newly completed query observations. */
export interface QueryFrame {
  type: 'queries';
  instance_id: string;
  cursor: string;
  reset: boolean;
  dropped: number;
  queries: Query[];
}

/** Connection state of the live query stream. */
export type StreamStatus = 'connecting' | 'connected' | 'reconnecting' | 'disconnected';

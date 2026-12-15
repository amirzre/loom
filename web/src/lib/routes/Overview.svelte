<script lang="ts">
  import type { DashboardState } from '../stores/dashboard';
  import type { Query, StreamStatus } from '../api/types';
  import { Activity, ArrowRight, Users, Timer, Layers } from '@lucide/svelte';
  import { number, uptime } from '../format';
  import TrafficChart from '../components/TrafficChart.svelte';
  import PoolSummary from '../components/PoolSummary.svelte';
  import QueryTable from '../components/QueryTable.svelte';
  import EmptyState from '../components/EmptyState.svelte';

  let {
    state: data,
    queries,
    queryStatus = 'connecting',
    onSelect,
  }: {
    state: DashboardState;
    queries: Query[];
    queryStatus?: StreamStatus;
    onSelect: (query: Query) => void;
  } = $props();

  let minutes = $state(5);
  let mode = $state<'qps' | 'p95'>('qps');

  const overview = $derived(data.overview);
  const qps = $derived(data.samples.at(-1)?.qps ?? null);
  const inUse = $derived(overview?.pools.reduce((sum, pool) => sum + pool.in_use, 0) ?? 0);
  const capacity = $derived(overview?.pools.reduce((sum, pool) => sum + pool.max_size, 0) ?? 0);
</script>

<div class="page-heading">
  <div>
    <div class="eyebrow page-eyebrow">DATABASE VISIBILITY</div>
    <h1>Overview</h1>
    <p>Your database traffic, at a glance.</p>
  </div>
  <span class="update-label">
    <span class="status-dot {data.status === 'connected' ? 'healthy' : 'warning'}"></span>
    {data.status === 'connected'
      ? 'Updating every 2s'
      : data.status === 'loading'
        ? 'Connecting'
        : 'Reconnecting'}
  </span>
</div>

{#if !overview}
  <div class="stats-strip skeleton-block" aria-label="Loading dashboard statistics">
    {#each [1, 2, 3, 4] as item (item)}
      <div class="stat skeleton">
        <span></span>
        <strong></strong>
      </div>
    {/each}
  </div>
  <div class="overview-grid">
    <div class="panel skeleton chart-skeleton"></div>
    <div class="panel skeleton chart-skeleton"></div>
  </div>
{:else}
  <div class="stats-strip">
    <div class="stat hero-stat">
      <div class="stat-label"><Activity size={15} />Query throughput</div>
      <div class="stat-number mono">
        {qps === null ? '—' : number(qps, 1)}
        <span>q/s</span>
      </div>
      <div class="stat-caption">
        {qps === null
          ? 'Collecting the first interval'
          : `${number(overview.total_queries)} queries since start`}
      </div>
    </div>

    <div class="stat">
      <div class="stat-label"><Users size={15} />Active clients</div>
      <div class="stat-number mono">{number(overview.active_clients)}</div>
      <div class="stat-caption">
        {overview.pooling_enabled
          ? `${inUse} of ${capacity} pool slots in use`
          : 'Direct connections'}
      </div>
    </div>

    <div class="stat">
      <div class="stat-label">
        <Timer size={15} />Backend latency
        <span class="tiny-tag">p95</span>
      </div>
      <div class="stat-number mono">
        {overview.backend_samples
          ? number(overview.backend_p95_ms, overview.backend_p95_ms < 10 ? 2 : 1)
          : '—'}
        <span>ms</span>
      </div>
      <div class="stat-caption">
        {overview.backend_samples
          ? `${number(overview.backend_samples)} recent successful executions`
          : 'Waiting for backend executions'}
      </div>
    </div>

    <div class="stat">
      <div class="stat-label"><Layers size={15} />Cache hits</div>
      <div class="stat-number mono">{number(overview.cache_hits)}</div>
      <div class="stat-caption">
        {overview.total_queries
          ? `${number((overview.cache_hits / overview.total_queries) * 100, 1)}% of completed queries`
          : 'No queries observed yet'}
      </div>
    </div>
  </div>

  <div class="overview-grid">
    <section class="panel throughput-panel">
      <header class="panel-heading">
        <div>
          <h2>Query traffic</h2>
          <p class="small text-muted">Throughput and latency as they happen.</p>
        </div>
        <label class="range-select">
          <span class="sr-only">Chart time range</span>
          <select bind:value={minutes}>
            <option value={5}>Last 5 minutes</option>
            <option value={15}>Last 15 minutes</option>
            <option value={60}>Last hour</option>
          </select>
        </label>
      </header>

      <div class="chart-tabs" role="group" aria-label="Chart metric">
        <button
          class:active={mode === 'qps'}
          aria-pressed={mode === 'qps'}
          onclick={() => (mode = 'qps')}
        >
          Throughput
        </button>
        <button
          class:active={mode === 'p95'}
          aria-pressed={mode === 'p95'}
          onclick={() => (mode = 'p95')}
        >
          Backend p95
        </button>
        <span class="chart-unit mono">
          {mode === 'qps' ? 'QUERIES / SEC' : 'MILLISECONDS'}
        </span>
      </div>

      <div class="chart-container">
        <TrafficChart samples={data.samples} {mode} {minutes} />
        {#if overview.total_queries === 0}
          <div class="chart-empty">
            <EmptyState
              title="Ready when your queries are"
              description="Traffic will appear here as applications connect to Loom."
            />
          </div>
        {:else if data.samples.length < 2}
          <div class="chart-empty">
            <EmptyState
              title="Building your traffic view"
              description="The first throughput interval will appear in a moment."
            />
          </div>
        {/if}
      </div>

      <footer class="chart-footer">
        <span>
          <span class="legend-line"></span>
          {mode === 'qps' ? 'Completed queries per second' : 'p95 of retained backend executions'}
        </span>
        <span class="text-muted">Observed while this dashboard is open</span>
      </footer>
    </section>

    <PoolSummary pools={overview.pools} pooling={overview.pooling_enabled} />
  </div>

  <section class="panel recent-panel">
    <header class="panel-heading">
      <div>
        <h2>
          Recent queries
          <span class="count-chip mono">{Math.min(queries.length, 6)}</span>
        </h2>
        <p class="small text-muted">
          Normalized query shapes. No literal values.
          {#if queryStatus !== 'connected'}
            <span class="query-feed-note">
              {queryStatus === 'connecting'
                ? 'Feed connecting…'
                : 'Feed reconnecting · recent rows may be stale'}
            </span>
          {/if}
        </p>
      </div>
      <a class="text-link" href="#/queries">View all queries<ArrowRight size={15} /></a>
    </header>
    <QueryTable queries={queries.slice(0, 6)} {onSelect} compact />
  </section>

  <div class="overview-footnotes">
    <span>
      <span class="status-dot {overview.running ? 'healthy' : 'warning'}"></span>
      {overview.running ? 'Proxy is accepting connections' : 'Proxy is not accepting connections'}
    </span>
    <span class="mono">
      Up {uptime(overview.uptime_seconds)}
      <span class="separator">/</span>
      {overview.version || 'dev'}
    </span>
  </div>
{/if}

<script lang="ts">
  import type { Overview } from '../api/types';
  import { Database, Server, ArrowDownToLine, Clock3 } from '@lucide/svelte';
  import { clock } from '../format';
  import Badge from '../components/Badge.svelte';
  import EmptyState from '../components/EmptyState.svelte';

  let { overview }: { overview: Overview | null } = $props();
</script>

<div class="page-heading">
  <div>
    <div class="eyebrow page-eyebrow">CONNECTION MANAGEMENT</div>
    <h1>Backends</h1>
    <p>Pool capacity and health for every configured target.</p>
  </div>
  <span class="update-label"><Database size={14} />{overview?.pools.length ?? 0} configured</span>
</div>

{#if !overview}
  <div class="panel skeleton chart-skeleton" aria-label="Loading backends"></div>
{:else if !overview.pools.length}
  <section class="panel">
    <EmptyState
      title="Direct connection mode"
      description="Loom is relaying traffic directly. Enable pooling to see connection capacity and backend health."
    />
  </section>
{:else}
  <div class="backend-grid">
    {#each overview.pools as pool (pool.name)}
      <section class="panel backend-card">
        <header class="panel-heading">
          <div class="backend-title">
            <span class="database-icon"><Database size={20} /></span>
            <div>
              <h2>{pool.name}</h2>
              <span class="small text-muted">PostgreSQL · {pool.role}</span>
            </div>
          </div>
          <Badge
            kind={pool.available ? 'healthy' : 'error'}
            label={pool.closed ? 'Closed' : pool.available ? 'Healthy' : 'Unavailable'}
          />
        </header>

        <div class="capacity-head">
          <span class="small text-muted">Pool utilization</span>
          <strong class="mono">
            {pool.in_use}
            <span>/ {pool.max_size}</span>
          </strong>
        </div>

        <div
          class="capacity-track"
          role="meter"
          aria-label="{pool.name} pool utilization"
          aria-valuenow={pool.in_use}
          aria-valuemin={0}
          aria-valuemax={pool.max_size}
        >
          <span
            class:high={pool.in_use / pool.max_size >= 0.8}
            style:width="{Math.min(100, (pool.in_use / Math.max(1, pool.max_size)) * 100)}%"
          ></span>
        </div>

        <div class="pool-counters">
          <div>
            <span>In use</span>
            <strong class="mono">{pool.in_use}</strong>
          </div>
          <div>
            <span>Idle</span>
            <strong class="mono">{pool.idle}</strong>
          </div>
          <div>
            <span>Checking</span>
            <strong class="mono">{pool.checking}</strong>
          </div>
          <div>
            <span>Waiting</span>
            <strong class="mono">{pool.waiters}</strong>
          </div>
        </div>

        <dl class="detail-list backend-details">
          <div>
            <dt><Server size={14} />Established</dt>
            <dd class="mono">{pool.established}</dd>
          </div>
          <div>
            <dt><ArrowDownToLine size={14} />Pending connections</dt>
            <dd class="mono">{pool.reservations}</dd>
          </div>
          <div>
            <dt><Clock3 size={14} />Last successful probe</dt>
            <dd class="mono">
              {pool.last_success.startsWith('0001') ? 'Not yet observed' : clock(pool.last_success)}
            </dd>
          </div>
        </dl>

        {#if !pool.available}
          <div class="backend-warning">
            This backend is unavailable for new routed work. Health probes continue automatically.
          </div>
        {/if}
      </section>
    {/each}
  </div>

  <div class="info-note">
    <Database size={16} />
    <p>
      Health checks run real queries. Busy pools skip probes without being marked unhealthy;
      recovery follows the configured success threshold.
    </p>
  </div>
{/if}

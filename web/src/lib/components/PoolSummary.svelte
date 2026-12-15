<script lang="ts">
  import type { Pool } from '../api/types';
  import { Database, ArrowUpRight } from '@lucide/svelte';
  import Badge from './Badge.svelte';
  import EmptyState from './EmptyState.svelte';

  let { pools, pooling }: { pools: Pool[]; pooling: boolean } = $props();

  const healthyCount = $derived(pools.filter((pool) => pool.available).length);
  const allHealthy = $derived(pools.length > 0 && pools.every((pool) => pool.available));
</script>

<section class="panel pool-summary">
  <header class="panel-heading">
    <h2>Backend health</h2>
    <a class="icon-button subtle" href="#/backends" aria-label="View backend details">
      <ArrowUpRight size={17} />
    </a>
  </header>

  {#if pools.length}
    <div class="health-headline">
      <strong class="mono">
        {healthyCount}
        <span>/ {pools.length}</span>
      </strong>
      <span class="text-muted small">backends healthy</span>
    </div>

    <div class="pool-list">
      {#each pools as pool (pool.name)}
        <a href="#/backends" class="pool-list-item">
          <span class="database-icon"><Database size={17} strokeWidth={1.5} /></span>
          <span class="pool-name">
            <strong>{pool.name}</strong>
            <span>{pool.role}</span>
          </span>
          <Badge
            kind={pool.available ? 'healthy' : 'error'}
            label={pool.available ? 'Healthy' : 'Unavailable'}
          />
        </a>
      {/each}
    </div>

    <footer class="panel-footnote">
      <span class="status-dot {allHealthy ? 'healthy' : 'error'}"></span>
      {allHealthy ? 'All backends operational' : 'One or more backends need attention'}
    </footer>
  {:else}
    <EmptyState
      title={pooling ? 'No backends available' : 'Direct connection mode'}
      description={pooling
        ? 'No pool snapshots are available yet.'
        : 'Queries are relayed directly. Pool health is available when pooling is enabled.'}
    />
  {/if}
</section>

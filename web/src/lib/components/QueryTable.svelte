<script lang="ts">
  import type { Query } from '../api/types';
  import { duration, clock, number } from '../format';
  import { ChevronRight } from '@lucide/svelte';
  import Sql from './Sql.svelte';
  import QueryBadges from './QueryBadges.svelte';
  import EmptyState from './EmptyState.svelte';

  let {
    queries,
    onSelect,
    compact = false,
  }: { queries: Query[]; onSelect: (query: Query) => void; compact?: boolean } = $props();
</script>

{#if queries.length === 0}
  <EmptyState />
{:else}
  <div class="table-scroll">
    <table class="query-table">
      <thead>
        <tr>
          <th>QUERY FINGERPRINT</th>
          <th>STATUS</th>
          <th class="numeric">BACKEND</th>
          {#if !compact}
            <th class="numeric">QUEUE</th>
            <th class="numeric">ROWS</th>
          {/if}
          <th class="numeric">TIME</th>
          <th><span class="sr-only">Inspect</span></th>
        </tr>
      </thead>
      <tbody>
        {#each queries as query}
          <tr>
            <td class="query-cell">
              <button class="query-link" onclick={() => onSelect(query)}>
                <Sql text={query.fingerprint.text} />
              </button>
              <span class="fingerprint-hash mono">
                {query.fingerprint.hash.slice(0, 12)}
              </span>
            </td>
            <td><QueryBadges {query} /></td>
            <td class="numeric mono">{duration(query.backend_ms)}</td>
            {#if !compact}
              <td class="numeric mono">{duration(query.queue_ms)}</td>
              <td class="numeric mono">{number(query.rows)}</td>
            {/if}
            <td class="numeric mono text-muted">{clock(query.timestamp)}</td>
            <td>
              <button
                class="icon-button subtle"
                aria-label="Inspect query {query.fingerprint.hash.slice(0, 8)}"
                onclick={() => onSelect(query)}
              >
                <ChevronRight size={15} />
              </button>
            </td>
          </tr>
        {/each}
      </tbody>
    </table>
  </div>
{/if}

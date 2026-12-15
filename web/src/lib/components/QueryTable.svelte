<script lang="ts">
  import type { Query } from '../api/types';
  import QueryRow from './QueryRow.svelte';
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
        {#each queries as query, index (query.sequence ?? `${query.timestamp}-${query.fingerprint.hash}-${index}`)}
          <QueryRow {query} {onSelect} {compact} />
        {/each}
      </tbody>
    </table>
  </div>
{/if}

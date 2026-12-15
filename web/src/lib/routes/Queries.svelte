<script lang="ts">
  import type { Query } from '../api/types';
  import { Search, Radio, X } from '@lucide/svelte';
  import QueryTable from '../components/QueryTable.svelte';
  import EmptyState from '../components/EmptyState.svelte';

  let { queries, onSelect }: { queries: Query[]; onSelect: (query: Query) => void } = $props();

  type FilterId = 'all' | 'slow' | 'anomalous' | 'errors';

  const filters: { id: FilterId; label: string; matches: (query: Query) => boolean }[] = [
    { id: 'all', label: 'All queries', matches: () => true },
    { id: 'slow', label: 'Slow', matches: (query) => query.slow },
    { id: 'anomalous', label: 'Anomalous', matches: (query) => query.anomalous },
    { id: 'errors', label: 'Errors', matches: (query) => query.failed },
  ];

  let filter = $state<FilterId>('all');
  let search = $state('');

  const activeFilter = $derived(filters.find((item) => item.id === filter)!);
  const filtered = $derived(
    queries.filter(
      (query) =>
        activeFilter.matches(query) &&
        `${query.fingerprint.text} ${query.fingerprint.hash} ${query.backend}`
          .toLowerCase()
          .includes(search.toLowerCase())
    )
  );
</script>

<div class="page-heading">
  <div>
    <div class="eyebrow page-eyebrow">QUERY INTELLIGENCE</div>
    <h1>Queries</h1>
    <p>Every execution has a story. Find the ones that matter.</p>
  </div>
  <span class="update-label"><Radio size={14} />Recent history</span>
</div>

<section class="panel">
  <div class="query-toolbar">
    <div class="filter-tabs" role="group" aria-label="Query classification">
      {#each filters as tab}
        <button
          class:active={filter === tab.id}
          aria-pressed={filter === tab.id}
          onclick={() => (filter = tab.id)}
        >
          {tab.label}
          <span class="mono">{queries.filter(tab.matches).length}</span>
        </button>
      {/each}
    </div>

    <label class="search-field">
      <Search size={15} />
      <input
        aria-label="Search query fingerprints"
        placeholder="Search fingerprints…"
        bind:value={search}
      />
      {#if search}
        <button class="icon-button subtle" aria-label="Clear search" onclick={() => (search = '')}>
          <X size={14} />
        </button>
      {/if}
      <kbd>/</kbd>
    </label>
  </div>

  {#if queries.length && !filtered.length}
    <EmptyState
      title="No matching queries"
      description="Try another fingerprint or choose a different classification."
    />
  {:else}
    <QueryTable queries={filtered} {onSelect} />
  {/if}

  <footer class="table-footer">
    <span>{filtered.length} of {queries.length} recent queries</span>
    <span>Backend, queue and client time are measured separately.</span>
  </footer>
</section>

<div class="classification-guide">
  <span>
    <i class="guide-dot slow"></i>
    <strong>Slow</strong>
    Above the absolute threshold
  </span>
  <span>
    <i class="guide-dot anomalous"></i>
    <strong>Anomalous</strong>
    Unusually slow for its own baseline
  </span>
</div>

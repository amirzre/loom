<script lang="ts">
  import type { Query, StreamStatus } from '../api/types';
  import { Search, Radio, X, Pause, Play, TriangleAlert } from '@lucide/svelte';
  import VirtualQueryTable from '../components/VirtualQueryTable.svelte';
  import EmptyState from '../components/EmptyState.svelte';

  let {
    queries,
    onSelect,
    status = 'connected',
    dropped = 0,
    notice = null,
  }: {
    queries: Query[];
    onSelect: (query: Query) => void;
    status?: StreamStatus;
    dropped?: number;
    notice?: string | null;
  } = $props();

  type FilterId = 'all' | 'slow' | 'anomalous' | 'errors';

  const filters: { id: FilterId; label: string; matches: (query: Query) => boolean }[] = [
    { id: 'all', label: 'All queries', matches: () => true },
    { id: 'slow', label: 'Slow', matches: (query) => query.slow },
    { id: 'anomalous', label: 'Anomalous', matches: (query) => query.anomalous },
    { id: 'errors', label: 'Errors', matches: (query) => query.failed },
  ];

  let paused = $state(false);
  let frozen = $state<Query[]>([]);
  let revision = $state(0);
  const visible = $derived(paused ? frozen : queries);

  /** Freeze the visible rows while the stream continues buffering in the background. */
  function pause(): void {
    if (!paused) {
      frozen = queries;
      paused = true;
    }
  }

  /** Show the latest buffer again and reset the virtual scroll position. */
  function resume(): void {
    paused = false;
    frozen = [];
    revision++;
  }

  let filter = $state<FilterId>('all');
  let search = $state('');
  const activeFilter = $derived(filters.find((item) => item.id === filter)!);
  const filtered = $derived(
    visible.filter(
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
  <div class="feed-controls">
    <span class="update-label" role="status">
      <span class="status-dot {status === 'connected' ? 'healthy' : 'warning'}"></span>
      {status === 'connected'
        ? 'Live feed'
        : status === 'connecting'
          ? 'Connecting'
          : 'Reconnecting'}
    </span>
    <button class="secondary-button" onclick={() => (paused ? resume() : pause())}>
      {#if paused}
        <Play size={14} />Resume feed
      {:else}
        <Pause size={14} />Pause feed
      {/if}
    </button>
  </div>
</div>

{#if status === 'reconnecting'}
  <div class="connection-banner" role="status">
    <Radio size={16} />Feed disconnected. Reconnecting automatically; retained queries remain
    visible.
  </div>
{/if}

{#if dropped > 0}
  <div class="connection-banner" role="status">
    <TriangleAlert size={16} />{dropped} queries were overwritten before this feed could read them. This
    view is a bounded window, not an audit log.
  </div>
{/if}

{#if notice}
  <div class="info-note stream-notice" role="status">{notice}</div>
{/if}

{#if paused}
  <div class="paused-banner" role="status">
    <Pause size={14} />
    <span>View paused. New queries continue arriving in the background.</span>
    <button class="text-link" onclick={resume}>Jump to latest</button>
  </div>
{/if}

<section class="panel">
  <div class="query-toolbar">
    <div class="filter-tabs" role="group" aria-label="Query classification">
      {#each filters as tab (tab.id)}
        <button
          class:active={filter === tab.id}
          aria-pressed={filter === tab.id}
          onclick={() => (filter = tab.id)}
        >
          {tab.label}
          <span class="mono">{visible.filter(tab.matches).length}</span>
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

  {#if visible.length && !filtered.length}
    <EmptyState
      title="No matching queries"
      description="Try another fingerprint or choose a different classification."
    />
  {:else if status === 'connecting' && !visible.length}
    <div class="query-loading" aria-label="Loading live queries">
      {#each [1, 2, 3] as row (row)}
        <div class="skeleton query-skeleton"></div>
      {/each}
    </div>
  {:else}
    <VirtualQueryTable
      queries={filtered}
      {onSelect}
      onBrowse={pause}
      resetKey={`${filter}-${search}-${revision}`}
    />
  {/if}

  <footer class="table-footer">
    <span>{filtered.length} of {visible.length} buffered queries · newest first</span>
    <span>Rolling window · up to 1,000 executions</span>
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

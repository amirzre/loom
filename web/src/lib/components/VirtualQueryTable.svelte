<script lang="ts">
  import type { Query } from '../api/types';
  import QueryRow from './QueryRow.svelte';
  import EmptyState from './EmptyState.svelte';

  /** Fixed row and header heights keep scroll math independent of DOM count. */
  const ROW_HEIGHT = 64;
  const HEADER_HEIGHT = 44;
  const OVERSCAN = 4;

  let {
    queries,
    onSelect,
    onBrowse,
    resetKey = '',
  }: {
    queries: Query[];
    onSelect: (query: Query) => void;
    onBrowse: () => void;
    resetKey?: string;
  } = $props();

  let scroller = $state<HTMLDivElement>();
  let scrollTop = $state(0);
  let viewport = $state(480);
  let lastReset = $state('');

  const start = $derived(
    Math.max(0, Math.floor(Math.max(0, scrollTop - HEADER_HEIGHT) / ROW_HEIGHT) - OVERSCAN)
  );
  const end = $derived(
    Math.min(queries.length, start + Math.ceil((viewport || 480) / ROW_HEIGHT) + OVERSCAN * 2)
  );

  $effect(() => {
    if (resetKey !== lastReset) {
      scrollTop = 0;
      if (scroller) {
        scroller.scrollTop = 0;
      }
      lastReset = resetKey;
    }
  });

  function handleScroll(event: Event): void {
    const element = event.currentTarget as HTMLDivElement;
    scrollTop = element.scrollTop;
    if (scrollTop > ROW_HEIGHT) {
      onBrowse();
    }
  }
</script>

{#if !queries.length}
  <EmptyState />
{:else}
  <div
    class="table-scroll virtual-scroll"
    bind:this={scroller}
    bind:clientHeight={viewport}
    onscroll={handleScroll}
  >
    <table
      class="query-table virtual-table"
      aria-label="Live query executions"
      aria-rowcount={queries.length + 1}
    >
      <thead>
        <tr aria-rowindex={1}>
          <th>QUERY FINGERPRINT</th>
          <th>STATUS</th>
          <th class="numeric">BACKEND</th>
          <th class="numeric">QUEUE</th>
          <th class="numeric">ROWS</th>
          <th class="numeric">TIME</th>
          <th><span class="sr-only">Inspect</span></th>
        </tr>
      </thead>
      <tbody>
        {#if start > 0}
          <tr class="virtual-spacer" aria-hidden="true">
            <td colspan="7" style:height="{start * ROW_HEIGHT}px"></td>
          </tr>
        {/if}

        {#each queries.slice(start, end) as query, index (query.sequence ?? `${query.timestamp}-${start + index}`)}
          <QueryRow {query} {onSelect} rowIndex={start + index + 2} />
        {/each}

        {#if end < queries.length}
          <tr class="virtual-spacer" aria-hidden="true">
            <td colspan="7" style:height="{(queries.length - end) * ROW_HEIGHT}px"></td>
          </tr>
        {/if}
      </tbody>
    </table>
  </div>
{/if}

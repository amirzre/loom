<script lang="ts">
  import type { Query } from '../api/types';
  import { duration, clock, number } from '../format';
  import { ChevronRight } from '@lucide/svelte';
  import Sql from './Sql.svelte';
  import QueryBadges from './QueryBadges.svelte';

  let {
    query,
    onSelect,
    compact = false,
    rowIndex,
  }: {
    query: Query;
    onSelect: (query: Query) => void;
    compact?: boolean;
    rowIndex?: number;
  } = $props();
</script>

<tr aria-rowindex={rowIndex}>
  <td class="query-cell">
    <button class="query-link" onclick={() => onSelect(query)}>
      <Sql text={query.fingerprint.text} />
    </button>
    <span class="fingerprint-hash mono">{query.fingerprint.hash.slice(0, 12)}</span>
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

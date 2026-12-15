<script lang="ts">
  import type { Query } from '../api/types';
  import Badge from './Badge.svelte';

  let { query }: { query: Query } = $props();
</script>

<div class="query-badges">
  {#if query.failed}
    <Badge kind="error" label="Error" />
  {/if}
  {#if query.slow}
    <Badge kind="slow" label="Slow" />
  {/if}
  {#if query.anomalous}
    <Badge kind="anomalous" label="Anomalous" />
  {/if}
  {#if query.cache_hit}
    <Badge kind="cache" label="Cached" />
  {/if}
  {#if !query.failed && !query.slow && !query.anomalous && !query.cache_hit}
    <span class="text-muted">Normal</span>
  {/if}
</div>

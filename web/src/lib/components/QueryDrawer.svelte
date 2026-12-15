<script lang="ts">
  import { onMount } from 'svelte';
  import type { Query } from '../api/types';
  import { duration, clock, number } from '../format';
  import { X, Copy, Check, ArrowDownRight } from '@lucide/svelte';
  import Sql from './Sql.svelte';
  import QueryBadges from './QueryBadges.svelte';

  let { query, onClose }: { query: Query; onClose: () => void } = $props();

  let dialog = $state<HTMLDialogElement>();
  let copied = $state(false);
  let timer: ReturnType<typeof setTimeout> | undefined;

  onMount(() => {
    dialog?.showModal();
    return () => clearTimeout(timer);
  });

  async function copy(): Promise<void> {
    try {
      await navigator.clipboard.writeText(query.fingerprint.text);
      copied = true;
      timer = setTimeout(() => (copied = false), 1600);
    } catch {
      copied = false;
    }
  }

  const latencyRows = $derived([
    { label: 'Pool queue', value: query.queue_ms, kind: 'queue' },
    { label: 'Backend round trip', value: query.backend_ms, kind: 'backend' },
    { label: 'Client transit', value: query.client_ms, kind: 'client' },
  ]);

  const max = $derived(Math.max(query.queue_ms, query.backend_ms, query.client_ms, 0.001));
</script>

<dialog
  bind:this={dialog}
  class="query-drawer"
  aria-labelledby="query-title"
  onclose={onClose}
  onclick={(event) => {
    if (event.target === dialog) onClose();
  }}
  onkeydown={(event) => {
    if (event.key === 'Escape') onClose();
  }}
>
  <div class="drawer-inner">
    <div class="drawer-top">
      <span class="eyebrow">QUERY INSPECTOR</span>
      <button class="icon-button" aria-label="Close query inspector" onclick={onClose}>
        <X size={18} />
      </button>
    </div>

    <h2 id="query-title">Execution details</h2>
    <div class="drawer-meta">
      <span class="mono text-muted">{clock(query.timestamp)}</span>
      <QueryBadges {query} />
    </div>

    <section class="sql-panel">
      <div class="panel-label">
        NORMALIZED QUERY
        <button
          class="icon-button subtle"
          aria-label={copied ? 'Copied' : 'Copy query fingerprint'}
          onclick={copy}
        >
          {#if copied}
            <Check size={15} />
          {:else}
            <Copy size={15} />
          {/if}
        </button>
      </div>
      <Sql text={query.fingerprint.text} />
    </section>

    <section>
      <h3 class="section-label">Latency breakdown</h3>
      <p class="text-muted small">Where time was spent during this execution.</p>

      <div class="latency-bars">
        {#each latencyRows as item (item.kind)}
          <div class="latency-row">
            <span>{item.label}</span>
            <strong class="mono">{duration(item.value)}</strong>
            <div class="latency-track">
              <span class={item.kind} style:width="{Math.max(0, (item.value / max) * 100)}%"></span>
            </div>
          </div>
        {/each}
      </div>

      <p class="fine-print">
        <ArrowDownRight size={14} />Client transit reflects the client network, not database
        performance.
      </p>
    </section>

    <section>
      <h3 class="section-label">Execution context</h3>
      <dl class="detail-list">
        <div>
          <dt>Result rows</dt>
          <dd class="mono">{number(query.rows)}</dd>
        </div>
        <div>
          <dt>Session</dt>
          <dd class="mono">{query.session_id || '—'}</dd>
        </div>
        <div>
          <dt>Backend</dt>
          <dd class="mono">{query.backend || (query.cache_hit ? 'Served from cache' : '—')}</dd>
        </div>
        <div>
          <dt>Baseline samples</dt>
          <dd class="mono">{number(query.baseline_samples)}</dd>
        </div>
        <div>
          <dt>Baseline p95</dt>
          <dd class="mono">
            {query.baseline_samples ? duration(query.baseline_p95_ms) : 'Warming up'}
          </dd>
        </div>
      </dl>
    </section>

    {#if query.slow}
      <div class="explanation slow">
        <strong>Slow query</strong>
        <p>Backend time exceeded the configured absolute slow-query threshold.</p>
      </div>
    {/if}

    {#if query.anomalous}
      <div class="explanation anomalous">
        <strong>Unusual for this query</strong>
        <p>This execution exceeded its own trained backend latency baseline.</p>
      </div>
    {/if}

    <footer class="drawer-footer">
      <span class="eyebrow">FINGERPRINT</span>
      <code>{query.fingerprint.hash}</code>
      <p>Literal values are normalized. Parameter values are not displayed.</p>
    </footer>
  </div>
</dialog>

<script lang="ts">
  import { Activity } from '@lucide/svelte';

  let {
    title = 'Waiting for the first query',
    description = 'Run a query through Loom and it will appear here.',
  }: { title?: string; description?: string } = $props();
</script>

<div class="empty-state">
  <span class="empty-icon"><Activity size={22} strokeWidth={1.3} /></span>
  <h3>{title}</h3>
  <p>{description}</p>
</div>

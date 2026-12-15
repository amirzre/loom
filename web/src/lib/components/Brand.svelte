<script lang="ts">
  let { compact = false }: { compact?: boolean } = $props();
</script>

<span class="brand" class:compact>
  <svg width="28" height="28" viewBox="0 0 32 32" fill="none" aria-hidden="true">
    <path
      d="M7 5v22h18M13 5v16h12M19 5v10h6"
      stroke="currentColor"
      stroke-width="3"
      stroke-linecap="square"
    />
  </svg>
  {#if !compact}
    <span>
      loom
      <span class="brand-period">.</span>
    </span>
  {/if}
</span>

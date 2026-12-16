<script lang="ts">
  import logoOnDark from '../../assets/loom-logo-light.svg';
  import logoOnLight from '../../assets/loom-logo-dark.svg';

  let { compact = false }: { compact?: boolean } = $props();
</script>

<span class="brand" class:compact role="img" aria-label="Loom">
  <img class="brand-icon" src="/favicon.svg" alt="" />
  {#if !compact}
    <img class="brand-wordmark brand-on-dark" src={logoOnDark} alt="" />
    <img class="brand-wordmark brand-on-light" src={logoOnLight} alt="" />
  {/if}
</span>

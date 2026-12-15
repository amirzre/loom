<script lang="ts">
  import { CircleCheck, TriangleAlert, CircleX, Activity, Circle } from '@lucide/svelte';

  type BadgeKind = 'healthy' | 'slow' | 'anomalous' | 'error' | 'neutral' | 'cache';

  let {
    kind = 'neutral',
    label,
  }: { kind?: BadgeKind; label: string } = $props();

  const icons = {
    healthy: CircleCheck,
    slow: TriangleAlert,
    anomalous: Activity,
    error: CircleX,
    neutral: Circle,
    cache: CircleCheck,
  };

  const Icon = $derived(icons[kind]);
</script>

<span class="badge {kind}">
  <Icon size={12} strokeWidth={1.7} />{label}
</span>

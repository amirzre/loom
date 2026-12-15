<script lang="ts">
  import type { Sample } from '../api/types';
  import { number, clock, duration } from '../format';

  let {
    samples,
    mode = 'qps',
    minutes = 5,
  }: { samples: Sample[]; mode?: 'qps' | 'p95'; minutes?: number } = $props();

  let hovered = $state<number | null>(null);
  let width = $state(900);

  // SVG viewBox geometry. Width tracks the rendered container via clientWidth.
  const height = 230;
  const left = 48;
  const right = 16;
  const top = 20;
  const bottom = 30;

  const data = $derived(
    samples.filter(
      (sample) =>
        sample.timestamp >= (samples.at(-1)?.timestamp ?? 0) - minutes * 60000 &&
        sample[mode] !== null
    )
  );

  const ceiling = $derived.by(() => {
    const value = Math.max(...data.map((sample) => sample[mode] ?? 0), mode === 'qps' ? 1 : 0.1);
    const power = 10 ** Math.floor(Math.log10(value));
    return Math.ceil(value / power / 0.5) * power * 0.5;
  });

  const first = $derived(data[0]?.timestamp ?? 0);
  const last = $derived(data.at(-1)?.timestamp ?? first + 1);

  const x = (timestamp: number) =>
    left + ((timestamp - first) / Math.max(1, last - first)) * (width - left - right);
  const y = (value: number) => height - bottom - (value / ceiling) * (height - top - bottom);

  const line = $derived(
    data
      .map(
        (sample, index) =>
          `${index ? 'L' : 'M'}${x(sample.timestamp).toFixed(2)},${y(sample[mode] ?? 0).toFixed(2)}`
      )
      .join(' ')
  );

  const selected = $derived(hovered === null ? undefined : data[hovered]);

  function move(event: PointerEvent): void {
    const bounds =
      event.currentTarget instanceof Element ? event.currentTarget.getBoundingClientRect() : null;
    if (!bounds || !data.length) {
      return;
    }

    const time =
      first +
      Math.max(
        0,
        Math.min(
          1,
          (((event.clientX - bounds.left) / bounds.width) * width - left) / (width - left - right)
        )
      ) *
        (last - first);
    hovered = data.reduce(
      (best, sample, index) =>
        Math.abs(sample.timestamp - time) < Math.abs(data[best].timestamp - time) ? index : best,
      0
    );
  }
</script>

<div
  class="traffic-chart"
  bind:clientWidth={width}
  role="group"
  aria-label="Traffic chart"
  onpointermove={move}
  onpointerleave={() => (hovered = null)}
>
  <svg
    viewBox="0 0 {width} {height}"
    role="img"
    aria-label={mode === 'qps'
      ? 'Observed query throughput over time, in queries per second'
      : 'Recent backend p95 latency over time, in milliseconds'}
  >
    {#each [0, 1, 2, 3, 4] as step}
      <line
        class="chart-grid"
        x1={left}
        x2={width - right}
        y1={y((ceiling * step) / 4)}
        y2={y((ceiling * step) / 4)}
      />
      <text class="chart-axis" x={left - 12} y={y((ceiling * step) / 4) + 4} text-anchor="end">
        {number((ceiling * step) / 4, 1)}
      </text>
    {/each}

    {#if data.length > 1}
      <path
        d={`${line} L${x(last)},${height - bottom} L${x(first)},${height - bottom} Z`}
        class="chart-area"
      />
      <path d={line} class="chart-line" />
    {:else if data.length === 1}
      <circle cx={x(first)} cy={y(data[0][mode] ?? 0)} r="3" class="chart-point" />
    {/if}

    {#if selected}
      <line
        class="chart-crosshair"
        x1={x(selected.timestamp)}
        x2={x(selected.timestamp)}
        y1={top}
        y2={height - bottom}
      />
      <circle
        cx={x(selected.timestamp)}
        cy={y(selected[mode] ?? 0)}
        r="4"
        class="chart-point"
      />
    {/if}

    {#if data.length}
      <text class="chart-axis" x={left} y={height - 6}>
        {clock(first).slice(0, last - first < 120000 ? 8 : 5)}
      </text>
      <text
        class="chart-axis"
        x={(left + width - right) / 2}
        y={height - 6}
        text-anchor="middle"
      >
        {clock((first + last) / 2).slice(0, last - first < 120000 ? 8 : 5)}
      </text>
      <text class="chart-axis" x={width - right} y={height - 6} text-anchor="end">
        {clock(last).slice(0, last - first < 120000 ? 8 : 5)}
      </text>
    {/if}
  </svg>

  {#if selected}
    <div class="chart-tooltip">
      <span class="mono text-muted">{clock(selected.timestamp)}</span>
      <strong class="mono">
        {mode === 'qps' ? `${number(selected.qps ?? 0, 1)} queries/s` : duration(selected.p95)}
      </strong>
    </div>
  {/if}
</div>

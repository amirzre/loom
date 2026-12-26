<script setup lang="ts">
const steps = [
  {
    number: '01',
    title: 'Point your driver at Loom',
    body: 'Keep your existing driver, queries and authentication flow. Change only the connection host and port.',
  },
  {
    number: '02',
    title: 'Watch real queries',
    body: 'Inspect normalized query shapes, queue time, backend latency, slow queries and anomalies in the embedded dashboard.',
  },
  {
    number: '03',
    title: 'Enable controls when ready',
    body: 'Turn on transaction pooling, read routing, explicit TLS and TTL caching with bounded, documented behavior.',
  },
]
</script>

<template>
  <section class="home-showcase" aria-label="How Loom fits into your stack">
    <div class="showcase-header">
      <p class="eyebrow">Built for database operations</p>
      <h2>One binary between your app and your database.</h2>
      <p class="lead">
        Loom stays out of your application code. It speaks the database wire
        protocol, exposes bounded diagnostics and keeps every optional control
        explicit.
      </p>
    </div>

    <div class="showcase-grid">
      <article v-for="step in steps" :key="step.number" class="showcase-card">
        <span class="step-number">{{ step.number }}</span>
        <h3>{{ step.title }}</h3>
        <p>{{ step.body }}</p>
      </article>
    </div>

    <div class="showcase-cta">
      <div>
        <h3>Ready to see your queries?</h3>
        <p>Run Loom against the disposable Compose database in under five minutes.</p>
      </div>
      <a class="showcase-button" href="/loom/guide/getting-started">
        Open the quickstart
        <svg viewBox="0 0 20 20" aria-hidden="true">
          <path d="M4 10h11M11 5l5 5-5 5" />
        </svg>
      </a>
    </div>
  </section>
</template>

<style scoped>
.home-showcase {
  max-width: 1152px;
  margin: 72px auto 0;
  padding: 0 24px;
}

.showcase-header {
  max-width: 720px;
  margin-bottom: 32px;
}

.eyebrow {
  margin: 0 0 10px;
  font-family: var(--vp-font-family-mono);
  font-size: 12px;
  font-weight: 600;
  letter-spacing: 0.14em;
  text-transform: uppercase;
  color: var(--vp-c-brand-1);
}

.showcase-header h2 {
  margin: 0 0 12px;
  font-family: var(--vp-font-family-mono);
  font-size: clamp(24px, 3vw, 34px);
  line-height: 1.2;
  letter-spacing: -0.02em;
  color: var(--vp-c-text-1);
}

.lead {
  margin: 0;
  font-size: 16px;
  line-height: 1.7;
  color: var(--vp-c-text-2);
}

.showcase-grid {
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  gap: 16px;
}

.showcase-card {
  position: relative;
  padding: 24px;
  border: 1px solid var(--vp-c-divider);
  border-radius: 14px;
  background: var(--loom-surface-1);
  transition:
    border-color 200ms ease,
    transform 200ms ease;
}

.showcase-card:hover {
  border-color: var(--vp-c-brand-1);
  transform: translateY(-2px);
}

.step-number {
  display: inline-block;
  margin-bottom: 16px;
  font-family: var(--vp-font-family-mono);
  font-size: 12px;
  font-weight: 600;
  color: var(--vp-c-brand-1);
}

.showcase-card h3 {
  margin: 0 0 8px;
  font-size: 16px;
  font-weight: 650;
  color: var(--vp-c-text-1);
}

.showcase-card p {
  margin: 0;
  font-size: 14px;
  line-height: 1.65;
  color: var(--vp-c-text-2);
}

.showcase-cta {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 24px;
  margin-top: 24px;
  padding: 24px 28px;
  border: 1px solid color-mix(in srgb, var(--vp-c-brand-1) 30%, transparent);
  border-radius: 14px;
  background:
    radial-gradient(circle at 0% 0%, rgba(47, 165, 148, 0.12), transparent 50%),
    var(--loom-surface-1);
}

.showcase-cta h3 {
  margin: 0 0 4px;
  font-size: 17px;
  color: var(--vp-c-text-1);
}

.showcase-cta p {
  margin: 0;
  font-size: 14px;
  color: var(--vp-c-text-2);
}

.showcase-button {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  flex: none;
  padding: 10px 16px;
  border-radius: 9px;
  background: var(--vp-button-brand-bg);
  color: var(--vp-button-brand-text);
  font-size: 14px;
  font-weight: 650;
  text-decoration: none;
  transition:
    background-color 180ms ease,
    color 180ms ease;
}

.showcase-button:hover {
  background: var(--vp-button-brand-hover-bg);
  color: var(--vp-button-brand-hover-text);
}

.showcase-button:active {
  background: var(--vp-button-brand-active-bg);
  color: var(--vp-button-brand-active-text);
}

.showcase-button svg {
  width: 16px;
  height: 16px;
  fill: none;
  stroke: currentColor;
  stroke-width: 1.8;
  stroke-linecap: round;
  stroke-linejoin: round;
}

@media (max-width: 768px) {
  .showcase-grid {
    grid-template-columns: 1fr;
  }

  .showcase-cta {
    align-items: flex-start;
    flex-direction: column;
  }
}

@media (prefers-reduced-motion: reduce) {
  .showcase-card,
  .showcase-button {
    transition: none;
  }
}
</style>

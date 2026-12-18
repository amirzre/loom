<template>
  <figure class="arch-figure">
    <div class="arch-row">
      <div class="arch-node">
        <span class="arch-kicker">Clients</span>
        <strong>Your application</strong>
        <span>pgx · psql · existing driver</span>
      </div>

      <div class="arch-arrow" aria-hidden="true">
        <span>PostgreSQL wire</span>
        <svg viewBox="0 0 56 12">
          <path d="M2 6h46M43 2l5 4-5 4" />
        </svg>
      </div>

      <div class="arch-node arch-node--brand">
        <span class="arch-kicker">Proxy</span>
        <strong>Loom</strong>
        <span>Pooling · routing · insights</span>
      </div>

      <div class="arch-arrow" aria-hidden="true">
        <span>PostgreSQL wire</span>
        <svg viewBox="0 0 56 12">
          <path d="M2 6h46M43 2l5 4-5 4" />
        </svg>
      </div>

      <div class="arch-node">
        <span class="arch-kicker">Database</span>
        <strong>PostgreSQL</strong>
        <span>Primary · optional replicas</span>
      </div>
    </div>

    <div class="arch-side">
      <span class="arch-side-line" aria-hidden="true" />
      <div class="arch-side-node">
        <span class="arch-kicker">Optional control plane</span>
        <strong>Dashboard &amp; admin API</strong>
        <span>Authenticated TLS listener · live query stream · /metrics</span>
      </div>
    </div>
    <figcaption>
      Default mode relays PostgreSQL authentication. Pooling, caching and routing
      are explicit opt-ins with documented consistency limits.
    </figcaption>
  </figure>
</template>

<style scoped>
.arch-figure {
  margin: 24px 0;
  padding: 24px;
  border: 1px solid var(--vp-c-divider);
  border-radius: 16px;
  background:
    radial-gradient(circle at 50% 0%, var(--loom-glow-sky), transparent 55%),
    var(--loom-surface-1);
}

.arch-row {
  display: grid;
  grid-template-columns: minmax(0, 1fr) auto minmax(0, 1fr) auto minmax(0, 1fr);
  align-items: center;
  gap: 8px;
}

.arch-node {
  display: flex;
  flex-direction: column;
  gap: 4px;
  padding: 14px;
  border: 1px solid var(--loom-border);
  border-radius: 12px;
  background: var(--loom-surface-2);
  text-align: center;
}

.arch-node strong {
  font-family: var(--vp-font-family-mono);
  font-size: 14px;
  color: var(--vp-c-text-1);
}

.arch-node span:last-child {
  font-size: 11px;
  color: var(--vp-c-text-3);
}

.arch-node--brand {
  border-color: color-mix(in srgb, var(--vp-c-brand-1) 55%, transparent);
  background: color-mix(in srgb, var(--vp-c-brand-1) 12%, var(--loom-surface-2));
  box-shadow: 0 0 28px -8px var(--vp-c-brand-1);
}

.arch-kicker {
  font-family: var(--vp-font-family-mono);
  font-size: 10px;
  font-weight: 600;
  letter-spacing: 0.1em;
  text-transform: uppercase;
  color: var(--vp-c-brand-1);
}

.arch-arrow {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 4px;
  min-width: 64px;
  font-size: 9px;
  color: var(--vp-c-text-3);
  white-space: nowrap;
}

.arch-arrow svg {
  width: 52px;
  height: 12px;
  fill: none;
  stroke: var(--vp-c-brand-1);
  stroke-width: 1.5;
  stroke-linecap: round;
  stroke-linejoin: round;
}

.arch-side {
  display: flex;
  flex-direction: column;
  align-items: center;
}

.arch-side-line {
  width: 1px;
  height: 22px;
  background: var(--vp-c-brand-1);
}

.arch-side-node {
  display: flex;
  flex-direction: column;
  gap: 3px;
  padding: 12px 18px;
  border: 1px dashed var(--loom-border-strong);
  border-radius: 12px;
  background: var(--loom-surface-2);
  text-align: center;
}

.arch-side-node strong {
  font-family: var(--vp-font-family-mono);
  font-size: 13px;
  color: var(--vp-c-text-1);
}

.arch-side-node span:last-child {
  font-size: 11px;
  color: var(--vp-c-text-3);
}

.arch-figure figcaption {
  margin-top: 20px;
  font-size: 12px;
  line-height: 1.6;
  color: var(--vp-c-text-3);
  text-align: center;
}

@media (max-width: 768px) {
  .arch-row {
    grid-template-columns: 1fr;
  }

  .arch-arrow {
    flex-direction: row;
    justify-content: center;
    min-width: 0;
  }

  .arch-arrow svg {
    transform: rotate(90deg);
    width: 32px;
  }
}
</style>

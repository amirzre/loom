<script setup lang="ts">
const rows = [
  { query: 'SELECT * FROM orders WHERE id = $1', time: '0.42 ms', status: 'ok' },
  { query: 'SELECT count(*) FROM orders', time: '1.18 ms', status: 'ok' },
  { query: 'SELECT * FROM sessions WHERE token = $1', time: '2.04 ms', status: 'slow' },
]
</script>

<template>
  <div class="hero-visual" aria-hidden="true">
    <div class="hv-glow" />
    <div class="hv-window">
      <div class="hv-bar">
        <span class="hv-dots"><i /><i /><i /></span>
        <span class="hv-title">loom · local proxy</span>
        <span class="hv-live"><i /> live</span>
      </div>

      <div class="hv-body">
        <div class="hv-flow">
          <span class="hv-node">application</span>
          <svg viewBox="0 0 40 12" class="hv-arrow">
            <path d="M2 6h30M27 2l5 4-5 4" />
          </svg>
          <span class="hv-node hv-node-brand">loom</span>
          <svg viewBox="0 0 40 12" class="hv-arrow">
            <path d="M2 6h30M27 2l5 4-5 4" />
          </svg>
          <span class="hv-node">postgresql</span>
        </div>

        <div class="hv-stats">
          <div class="hv-stat">
            <span class="hv-label">backend p95</span>
            <span class="hv-value">1.82 <small>ms</small></span>
          </div>
          <div class="hv-stat">
            <span class="hv-label">active clients</span>
            <span class="hv-value">24</span>
          </div>
          <div class="hv-stat">
            <span class="hv-label">cache hit rate</span>
            <span class="hv-value">68<small>%</small></span>
          </div>
        </div>

        <div class="hv-rows">
          <div v-for="row in rows" :key="row.query" class="hv-row">
            <span class="hv-status" :class="`hv-status-${row.status}`" />
            <code class="hv-query">{{ row.query }}</code>
            <span class="hv-time">{{ row.time }}</span>
          </div>
        </div>
      </div>
    </div>
  </div>
</template>

<style scoped>
.hero-visual {
  position: relative;
  width: 100%;
  max-width: 520px;
  margin: 0 auto;
  perspective: 1200px;
}

.hv-glow {
  position: absolute;
  inset: -18% -12%;
  border-radius: 48px;
  background:
    radial-gradient(circle at 20% 20%, rgba(47, 165, 148, 0.26), transparent 55%),
    radial-gradient(circle at 80% 30%, rgba(56, 189, 248, 0.2), transparent 55%),
    radial-gradient(circle at 50% 95%, rgba(56, 189, 248, 0.12), transparent 60%);
  filter: blur(24px);
  pointer-events: none;
}

.hv-window {
  position: relative;
  overflow: hidden;
  border: 1px solid var(--loom-border);
  border-radius: 18px;
  background: linear-gradient(155deg, var(--loom-surface-2), var(--loom-surface-1));
  box-shadow:
    0 30px 70px -30px rgba(0, 0, 0, 0.65),
    inset 0 1px 0 rgba(255, 255, 255, 0.06);
  transform: rotateY(-5deg) rotateX(1.5deg);
  transition: transform 300ms ease;
}

.hv-window:hover {
  transform: rotateY(-2deg) rotateX(0.5deg) translateY(-2px);
}

.hv-bar {
  display: flex;
  align-items: center;
  gap: 12px;
  padding: 12px 16px;
  border-bottom: 1px solid var(--loom-border-subtle);
  background: rgba(255, 255, 255, 0.03);
  font-family: var(--vp-font-family-mono);
  font-size: 11px;
  color: var(--vp-c-text-2);
}

.hv-dots {
  display: inline-flex;
  gap: 6px;
}

.hv-dots i {
  width: 9px;
  height: 9px;
  border-radius: 50%;
  background: var(--loom-border-strong);
}

.hv-dots i:first-child {
  background: #ef6b6b;
}

.hv-dots i:nth-child(2) {
  background: #e7b85c;
}

.hv-dots i:last-child {
  background: #4fc3a1;
}

.hv-title {
  flex: 1;
  text-align: center;
  letter-spacing: 0.02em;
}

.hv-live {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  padding: 3px 8px;
  border: 1px solid rgba(47, 165, 148, 0.35);
  border-radius: 999px;
  background: rgba(47, 165, 148, 0.1);
  color: #5eead4;
  font-size: 10px;
  text-transform: uppercase;
  letter-spacing: 0.08em;
}

.hv-live i {
  width: 6px;
  height: 6px;
  border-radius: 50%;
  background: #5eead4;
  box-shadow: 0 0 10px #5eead4;
  animation: pulse 2.4s ease-in-out infinite;
}

.hv-body {
  padding: 18px;
}

.hv-flow {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  margin-bottom: 16px;
}

.hv-node {
  flex: 1;
  padding: 8px 10px;
  border: 1px solid var(--loom-border-subtle);
  border-radius: 9px;
  background: rgba(255, 255, 255, 0.025);
  font-family: var(--vp-font-family-mono);
  font-size: 10px;
  color: var(--vp-c-text-2);
  text-align: center;
  white-space: nowrap;
}

.hv-node-brand {
  border-color: rgba(56, 189, 248, 0.45);
  background: rgba(56, 189, 248, 0.12);
  color: var(--vp-c-brand-1);
  box-shadow: 0 0 24px rgba(56, 189, 248, 0.12);
}

.hv-arrow {
  width: 34px;
  height: 12px;
  flex: none;
  fill: none;
  stroke: var(--loom-border-strong);
  stroke-width: 1.5;
  stroke-linecap: round;
  stroke-linejoin: round;
}

.hv-stats {
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  gap: 8px;
  margin-bottom: 16px;
}

.hv-stat {
  display: flex;
  flex-direction: column;
  gap: 4px;
  padding: 10px;
  border: 1px solid var(--loom-border-subtle);
  border-radius: 10px;
  background: rgba(255, 255, 255, 0.025);
}

.hv-label {
  font-size: 9px;
  text-transform: uppercase;
  letter-spacing: 0.08em;
  color: var(--vp-c-text-3);
}

.hv-value {
  font-family: var(--vp-font-family-mono);
  font-size: 15px;
  font-weight: 600;
  color: var(--vp-c-text-1);
}

.hv-value small {
  font-size: 10px;
  font-weight: 500;
  color: var(--vp-c-text-3);
}

.hv-rows {
  display: flex;
  flex-direction: column;
  gap: 6px;
}

.hv-row {
  display: flex;
  align-items: center;
  gap: 10px;
  padding: 9px 10px;
  border: 1px solid var(--loom-border-subtle);
  border-radius: 8px;
  background: rgba(0, 0, 0, 0.16);
}

.hv-status {
  width: 7px;
  height: 7px;
  flex: none;
  border-radius: 50%;
}

.hv-status-ok {
  background: #4fc3a1;
  box-shadow: 0 0 8px rgba(79, 195, 161, 0.7);
}

.hv-status-slow {
  background: #f0b85c;
  box-shadow: 0 0 8px rgba(240, 184, 92, 0.7);
}

.hv-query {
  flex: 1;
  overflow: hidden;
  font-family: var(--vp-font-family-mono);
  font-size: 10px;
  color: var(--vp-c-text-2);
  text-overflow: ellipsis;
  white-space: nowrap;
}

.hv-time {
  font-family: var(--vp-font-family-mono);
  font-size: 10px;
  color: var(--vp-c-text-3);
}

@keyframes pulse {
  0%,
  100% {
    opacity: 1;
  }
  50% {
    opacity: 0.35;
  }
}

@media (prefers-reduced-motion: reduce) {
  .hv-window,
  .hv-live i {
    transition: none;
    animation: none;
  }
}

@media (max-width: 639px) {
  .hv-window {
    transform: none;
  }

  .hv-flow {
    gap: 4px;
  }

  .hv-arrow {
    width: 20px;
  }
}
</style>

<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'

type OperatingSystem = 'windows' | 'macos' | 'linux'
type Architecture = 'amd64' | 'arm64'

interface NavigatorUADataLike {
  getHighEntropyValues?: (hints: string[]) => Promise<{ architecture?: string }>
}

const repo = 'amirzre/loom'
const releasesUrl = `https://github.com/${repo}/releases`

const osOptions: Array<{ value: OperatingSystem; label: string }> = [
  { value: 'windows', label: 'Windows' },
  { value: 'macos', label: 'macOS' },
  { value: 'linux', label: 'Linux' },
]

const archOptions: Array<{ value: Architecture; label: string }> = [
  { value: 'amd64', label: 'x64' },
  { value: 'arm64', label: 'ARM64' },
]

const assetOs: Record<OperatingSystem, string> = {
  windows: 'windows',
  macos: 'darwin',
  linux: 'linux',
}

const osLabels: Record<OperatingSystem, string> = {
  windows: 'Windows',
  macos: 'macOS',
  linux: 'Linux',
}

const archLabels: Record<Architecture, string> = {
  amd64: 'x64',
  arm64: 'ARM64',
}

const selectedOs = ref<OperatingSystem>('windows')
const selectedArch = ref<Architecture>('amd64')
const releaseTag = ref('')
const loading = ref(true)
const loadFailed = ref(false)

const extension = computed(() => (selectedOs.value === 'windows' ? 'zip' : 'tar.gz'))
const version = computed(() => releaseTag.value.replace(/^v/, ''))
const assetName = computed(
  () =>
    `loom_${version.value || 'VERSION'}_${assetOs[selectedOs.value]}_${selectedArch.value}.${extension.value}`,
)
const downloadUrl = computed(() =>
  releaseTag.value
    ? `${releasesUrl}/download/${releaseTag.value}/${assetName.value}`
    : `${releasesUrl}/latest`,
)
const buttonLabel = computed(() => {
  if (!releaseTag.value) {
    return 'Open GitHub Releases'
  }
  return `Download for ${osLabels[selectedOs.value]} ${archLabels[selectedArch.value]}`
})

// Detect the visitor's operating system from the user agent.
function detectOperatingSystem(): OperatingSystem {
  const userAgent = navigator.userAgent.toLowerCase()
  if (userAgent.includes('win')) return 'windows'
  if (userAgent.includes('mac')) return 'macos'
  if (userAgent.includes('linux')) return 'linux'
  return 'windows'
}

// Detect the visitor's CPU architecture, preferring User-Agent Client Hints.
async function detectArchitecture(): Promise<Architecture> {
  const userAgentData = (navigator as Navigator & { userAgentData?: NavigatorUADataLike }).userAgentData
  if (userAgentData?.getHighEntropyValues) {
    try {
      const values = await userAgentData.getHighEntropyValues(['architecture'])
      if (values.architecture === 'arm') return 'arm64'
      if (values.architecture === 'x86') return 'amd64'
    } catch {
      // Fall back to the user agent heuristic below.
    }
  }
  if (/arm64|aarch64|arm/i.test(navigator.userAgent)) return 'arm64'
  return 'amd64'
}

onMounted(async () => {
  selectedOs.value = detectOperatingSystem()
  selectedArch.value = await detectArchitecture()

  try {
    const response = await fetch(`https://api.github.com/repos/${repo}/releases/latest`, {
      headers: { Accept: 'application/vnd.github+json' },
    })
    if (!response.ok) {
      throw new Error(`GitHub API returned ${response.status}`)
    }

    const release = (await response.json()) as { tag_name?: string }
    if (!release.tag_name) {
      throw new Error('Release tag is missing')
    }
    releaseTag.value = release.tag_name
  } catch {
    loadFailed.value = true
  } finally {
    loading.value = false
  }
})
</script>

<template>
  <section class="release-download" aria-label="Download a Loom release">
    <div class="rd-header">
      <div>
        <p class="rd-eyebrow">Direct download</p>
        <h3>Get the right archive</h3>
        <p class="rd-lead">
          Choose your platform and architecture. The download comes straight from
          the latest GitHub release.
        </p>
      </div>
      <span v-if="releaseTag" class="rd-version">{{ releaseTag }}</span>
      <span v-else-if="loading" class="rd-version">Checking latest release…</span>
      <span v-else class="rd-version rd-version-muted">GitHub Releases</span>
    </div>

    <div class="rd-controls">
      <div class="rd-group">
        <span class="rd-label">Operating system</span>
        <div class="rd-options" role="group" aria-label="Operating system">
          <button
            v-for="option in osOptions"
            :key="option.value"
            type="button"
            class="rd-option"
            :class="{ 'is-selected': selectedOs === option.value }"
            :aria-pressed="selectedOs === option.value"
            @click="selectedOs = option.value"
          >
            {{ option.label }}
          </button>
        </div>
      </div>

      <div class="rd-group">
        <span class="rd-label">Architecture</span>
        <div class="rd-options" role="group" aria-label="Architecture">
          <button
            v-for="option in archOptions"
            :key="option.value"
            type="button"
            class="rd-option"
            :class="{ 'is-selected': selectedArch === option.value }"
            :aria-pressed="selectedArch === option.value"
            @click="selectedArch = option.value"
          >
            {{ option.label }}
          </button>
        </div>
      </div>
    </div>

    <div class="rd-action">
      <a class="rd-button" :href="downloadUrl" :title="assetName">
        {{ buttonLabel }}
        <svg viewBox="0 0 20 20" aria-hidden="true">
          <path d="M10 3v9m0 0 3.5-3.5M10 12 6.5 8.5M4 16h12" />
        </svg>
      </a>
      <a
        class="rd-releases"
        :href="releasesUrl"
        target="_blank"
        rel="noopener noreferrer"
      >
        All releases on GitHub
      </a>
    </div>

    <p v-if="releaseTag" class="rd-file">
      <code>{{ assetName }}</code>
    </p>
    <p class="rd-note" :class="{ 'rd-note-error': loadFailed }">
      <template v-if="loadFailed">
        Could not read the latest release automatically. The button above opens
        the releases page.
      </template>
      <template v-else>
        Extract the archive and put <code>loom</code> (or <code>loom.exe</code>) on
        your <code>PATH</code> so <code>loom version</code> works from any
        terminal.
      </template>
    </p>
  </section>
</template>

<style scoped>
.release-download {
  margin: 24px 0;
  padding: 24px;
  border: 1px solid var(--vp-c-divider);
  border-radius: 14px;
  background: var(--loom-surface-1);
}

.rd-header {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 16px;
  margin-bottom: 20px;
}

.rd-eyebrow {
  margin: 0 0 8px;
  font-family: var(--vp-font-family-mono);
  font-size: 11px;
  font-weight: 600;
  letter-spacing: 0.12em;
  text-transform: uppercase;
  color: var(--vp-c-brand-1);
}

.rd-header h3 {
  margin: 0 0 6px;
  font-size: 18px;
  line-height: 1.3;
  color: var(--vp-c-text-1);
}

.rd-lead {
  max-width: 560px;
  margin: 0;
  font-size: 14px;
  line-height: 1.6;
  color: var(--vp-c-text-2);
}

.rd-version {
  flex: none;
  padding: 4px 10px;
  border: 1px solid color-mix(in srgb, var(--vp-c-brand-1) 35%, transparent);
  border-radius: 999px;
  background: var(--vp-c-brand-soft);
  color: var(--vp-c-brand-1);
  font-family: var(--vp-font-family-mono);
  font-size: 12px;
  font-weight: 600;
  white-space: nowrap;
}

.rd-version-muted {
  border-color: var(--vp-c-divider);
  background: transparent;
  color: var(--vp-c-text-2);
}

.rd-controls {
  display: flex;
  flex-wrap: wrap;
  gap: 20px;
  margin-bottom: 20px;
}

.rd-group {
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.rd-label {
  font-size: 12px;
  font-weight: 600;
  color: var(--vp-c-text-2);
}

.rd-options {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
}

.rd-option {
  padding: 7px 12px;
  border: 1px solid var(--vp-c-divider);
  border-radius: 8px;
  background: transparent;
  color: var(--vp-c-text-2);
  font-size: 13px;
  font-weight: 500;
  cursor: pointer;
  transition:
    border-color 160ms ease,
    background-color 160ms ease,
    color 160ms ease;
}

.rd-option:hover {
  border-color: var(--vp-c-brand-1);
  color: var(--vp-c-text-1);
}

.rd-option.is-selected {
  border-color: var(--vp-c-brand-1);
  background: var(--vp-c-brand-soft);
  color: var(--vp-c-brand-1);
  font-weight: 650;
}

.rd-option:focus-visible,
.rd-button:focus-visible,
.rd-releases:focus-visible {
  outline: 2px solid var(--vp-c-brand-1);
  outline-offset: 2px;
}

.rd-action {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 14px;
}

.rd-button {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  padding: 11px 16px;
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

.rd-button:hover {
  background: var(--vp-button-brand-hover-bg);
  color: var(--vp-button-brand-hover-text);
}

.rd-button:active {
  background: var(--vp-button-brand-active-bg);
  color: var(--vp-button-brand-active-text);
}

.rd-button svg {
  width: 17px;
  height: 17px;
  fill: none;
  stroke: currentColor;
  stroke-width: 1.8;
  stroke-linecap: round;
  stroke-linejoin: round;
}

.rd-releases {
  font-size: 13px;
  color: var(--vp-c-text-2);
  text-decoration: underline;
  text-underline-offset: 3px;
}

.rd-releases:hover {
  color: var(--vp-c-brand-1);
}

.rd-file {
  margin: 12px 0 0;
  font-size: 12px;
  color: var(--vp-c-text-2);
}

.rd-note {
  margin: 12px 0 0;
  font-size: 13px;
  line-height: 1.6;
  color: var(--vp-c-text-2);
}

.rd-note-error {
  color: var(--vp-c-warning-1);
}

@media (max-width: 639px) {
  .release-download {
    padding: 20px;
  }

  .rd-header {
    flex-direction: column;
  }

  .rd-button {
    width: 100%;
    justify-content: center;
  }
}

@media (prefers-reduced-motion: reduce) {
  .rd-option,
  .rd-button {
    transition: none;
  }
}
</style>

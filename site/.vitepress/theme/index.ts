import DefaultTheme from 'vitepress/theme-without-fonts'
import type { Theme } from 'vitepress'
import { h } from 'vue'

import '@fontsource-variable/jetbrains-mono'
import './custom.css'

import HeroVisual from './components/HeroVisual.vue'
import HomeShowcase from './components/HomeShowcase.vue'
import ArchitectureFlow from './components/ArchitectureFlow.vue'
import ReleaseDownload from './components/ReleaseDownload.vue'

export default {
  extends: DefaultTheme,
  Layout() {
    return h(DefaultTheme.Layout, null, {
      'home-hero-image': () => h(HeroVisual),
    })
  },
  enhanceApp({ app }) {
    app.component('HomeShowcase', HomeShowcase)
    app.component('ArchitectureFlow', ArchitectureFlow)
    app.component('ReleaseDownload', ReleaseDownload)
  },
} satisfies Theme

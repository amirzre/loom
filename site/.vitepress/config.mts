import { defineConfig } from 'vitepress'

const guideItems = [
  { text: 'Introduction', link: '/guide/introduction' },
  { text: 'How Loom compares', link: '/guide/comparison' },
  { text: 'Getting started', link: '/guide/getting-started' },
  { text: 'Installation', link: '/guide/installation' },
  { text: 'Architecture', link: '/guide/architecture' },
]

const integrationItems = [
  { text: 'Overview', link: '/guide/integrations/' },
  { text: 'Go with pgx', link: '/guide/integrations/go-pgx' },
  { text: 'Django', link: '/guide/integrations/django' },
  { text: 'Ruby on Rails', link: '/guide/integrations/rails' },
  { text: 'Prisma', link: '/guide/integrations/prisma' },
]

const featureItems = [
  { text: 'Configuration', link: '/guide/configuration' },
  { text: 'Hot reload', link: '/guide/hot-reload' },
  { text: 'Connection pooling', link: '/guide/pooling' },
  { text: 'Routing & health', link: '/guide/routing' },
  { text: 'Query insights', link: '/guide/query-insights' },
  { text: 'Result caching', link: '/guide/caching' },
  { text: 'TLS', link: '/guide/tls' },
  { text: 'Dashboard', link: '/guide/dashboard' },
  { text: 'Metrics', link: '/guide/metrics' },
  { text: 'Webhooks', link: '/guide/webhooks' },
  { text: 'Benchmarking', link: '/guide/benchmarking' },
]

const referenceItems = [
  { text: 'Configuration reference', link: '/reference/configuration' },
  { text: 'CLI reference', link: '/reference/cli' },
]

const operationItems = [
  { text: 'Deployment', link: '/operations/deployment' },
  { text: 'Security', link: '/operations/security' },
  { text: 'Consistency & limits', link: '/operations/limits' },
  { text: 'Troubleshooting', link: '/operations/troubleshooting' },
]

const projectItems = [
  { text: 'Contributing', link: '/contributing' },
  { text: 'Releases', link: '/releases' },
]

export default defineConfig({
  title: 'Loom',
  titleTemplate: ':title · Loom',
  description:
    'A lightweight database proxy with query insights, pooling, routing, caching and an embedded dashboard.',
  lang: 'en-US',
  base: '/loom/',
  appearance: true,
  head: [
    ['link', { rel: 'icon', type: 'image/svg+xml', href: '/loom/favicon.svg' }],
    ['meta', { name: 'theme-color', content: '#0b0f14' }],
    ['meta', { name: 'color-scheme', content: 'dark light' }],
    ['meta', { property: 'og:type', content: 'website' }],
    ['meta', { property: 'og:title', content: 'Loom documentation' }],
    [
      'meta',
      {
        property: 'og:description',
        content:
          'One binary. Zero code changes. Total database visibility.',
      },
    ],
    [
      'meta',
      {
        property: 'og:image',
        content: 'https://amirzre.github.io/loom/social-preview.png',
      },
    ],
    ['meta', { name: 'twitter:card', content: 'summary_large_image' }],
    [
      'meta',
      {
        name: 'twitter:image',
        content: 'https://amirzre.github.io/loom/social-preview.png',
      },
    ],
  ],
  markdown: {
    theme: {
      light: 'github-light',
      dark: 'one-dark-pro',
    },
  },
  themeConfig: {
    logo: '/favicon.svg',
    siteTitle: 'Loom',
    nav: [
      { text: 'Guide', link: '/guide/getting-started', activeMatch: '/guide/' },
      { text: 'Reference', link: '/reference/configuration', activeMatch: '/reference/' },
      { text: 'Operations', link: '/operations/deployment', activeMatch: '/operations/' },
      { text: 'Contributing', link: '/contributing', activeMatch: '/contributing' },
      { text: 'Releases', link: '/releases', activeMatch: '/releases' },
    ],
    sidebar: [
      { text: 'Start here', items: guideItems },
      { text: 'Integrations', items: integrationItems },
      { text: 'Features', items: featureItems },
      { text: 'Reference', items: referenceItems },
      { text: 'Operations', items: operationItems },
      { text: 'Project', items: projectItems },
    ],
    search: {
      provider: 'local',
      options: {
        detailedView: true,
      },
    },
    outline: {
      level: [2, 3],
      label: 'On this page',
    },
    socialLinks: [
      { icon: 'github', link: 'https://github.com/amirzre/loom' },
    ],
    editLink: {
      pattern: 'https://github.com/amirzre/loom/edit/main/site/:path',
      text: 'Edit this page on GitHub',
    },
    docFooter: {
      prev: 'Previous page',
      next: 'Next page',
    },
    footer: {
      message: 'Released under the MIT License.',
      copyright: 'Copyright © 2026 Loom',
    },
  },
})

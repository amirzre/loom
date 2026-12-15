<script lang="ts">
  import { onMount, tick } from 'svelte';
  import {
    LayoutDashboard,
    Radio,
    Database,
    ChevronRight,
    Sun,
    Moon,
    LogOut,
    CircleHelp,
    X,
    PanelLeftClose,
    PanelLeftOpen,
    ShieldCheck,
    TriangleAlert,
  } from '@lucide/svelte';
  import { api } from './lib/api/client';
  import { dashboard } from './lib/stores/dashboard';
  import { liveQueries } from './lib/stores/liveQueries';
  import type { Query } from './lib/api/types';
  import Brand from './lib/components/Brand.svelte';
  import SignIn from './lib/components/SignIn.svelte';
  import QueryDrawer from './lib/components/QueryDrawer.svelte';
  import Overview from './lib/routes/Overview.svelte';
  import Queries from './lib/routes/Queries.svelte';
  import Backends from './lib/routes/Backends.svelte';

  const navigation = [
    { id: 'overview', label: 'Overview', icon: LayoutDashboard, key: '1' },
    { id: 'queries', label: 'Queries', icon: Radio, key: '2' },
    { id: 'backends', label: 'Backends', icon: Database, key: '3' },
  ];

  let signedIn = $state(false);
  let notice = $state('');
  let route = $state('overview');
  let collapsed = $state(false);
  let help = $state(false);
  let selected = $state<Query | null>(null);
  let theme = $state('dark');
  let helpDialog = $state<HTMLDialogElement>();
  let stop: (() => void) | undefined;

  const currentLabel = $derived(navigation.find((item) => item.id === route)?.label ?? 'Overview');

  /** Update the active route from the URL hash and close any open drawer. */
  function changeRoute(): void {
    const next = window.location.hash.slice(2);
    route = navigation.some((item) => item.id === next) ? next : 'overview';
    selected = null;
    window.scrollTo(0, 0);
  }

  /** Clear session state and optionally explain why the user was signed out. */
  function signOut(message = ''): void {
    stop?.();
    stop = undefined;
    api.clear();
    selected = null;
    help = false;
    signedIn = false;
    notice = message;
  }

  /** Start dashboard polling after a successful token check. */
  function connect(): void {
    signedIn = true;
    notice = '';
    const expired = () => signOut('Your session ended. Enter your token to reconnect.');
    const stopOverview = dashboard.start(expired);
    const stopQueries = liveQueries.start(expired);
    stop = () => {
      stopOverview();
      stopQueries();
    };
  }

  /** Flip the color scheme and remember the choice when storage is available. */
  function toggleTheme(): void {
    theme = theme === 'dark' ? 'light' : 'dark';
    document.documentElement.dataset.theme = theme;
    try {
      localStorage.setItem('loom.theme', theme);
    } catch {
      // Theme persistence is optional.
    }
  }

  async function showHelp(): Promise<void> {
    help = true;
    await tick();
    helpDialog?.showModal();
  }

  /** Handle single-key navigation shortcuts outside form controls and dialogs. */
  function keyboard(event: KeyboardEvent): void {
    const element = event.target as HTMLElement;
    const typing = element.closest('input, textarea, select, [contenteditable="true"]');
    if (!signedIn || event.metaKey || event.ctrlKey || event.altKey || typing || selected || help) {
      return;
    }

    if (event.key === '?') {
      event.preventDefault();
      void showHelp();
    }

    if (event.key === '/') {
      event.preventDefault();
      window.location.hash = '/queries';
      route = 'queries';
      void tick().then(() =>
        document
          .querySelector<HTMLInputElement>('[aria-label="Search query fingerprints"]')
          ?.focus()
      );
    }

    const item = navigation.find((entry) => entry.key === event.key);
    if (item) {
      window.location.hash = `/${item.id}`;
    }
  }

  onMount(() => {
    theme = document.documentElement.dataset.theme ?? 'dark';
    changeRoute();
    window.addEventListener('hashchange', changeRoute);
    window.addEventListener('keydown', keyboard);
    return () => {
      stop?.();
      window.removeEventListener('hashchange', changeRoute);
      window.removeEventListener('keydown', keyboard);
    };
  });
</script>

<svelte:head>
  <title>Loom · {signedIn ? currentLabel : 'Database visibility'}</title>
</svelte:head>

{#if !signedIn}
  <SignIn onConnect={connect} {notice} />
{:else}
  <a
    href="#main"
    class="skip-link"
    onclick={(event) => {
      event.preventDefault();
      document.getElementById('main')?.focus();
    }}
  >
    Skip to content
  </a>

  <div class="app-shell" class:collapsed>
    <aside class="sidebar" aria-label="Main navigation">
      <div class="sidebar-brand">
        <a href="#/overview" aria-label="Loom overview"><Brand compact={collapsed} /></a>
        <button
          class="icon-button sidebar-collapse"
          onclick={() => (collapsed = !collapsed)}
          aria-label={collapsed ? 'Expand navigation' : 'Collapse navigation'}
        >
          {#if collapsed}
            <PanelLeftOpen size={16} />
          {:else}
            <PanelLeftClose size={16} />
          {/if}
        </button>
      </div>

      <div class="instance-switch">
        <span class="instance-icon">
          <Database size={18} strokeWidth={1.5} />
        </span>
        {#if !collapsed}
          <span>
            <strong>Current instance</strong>
            <small>PostgreSQL proxy</small>
          </span>
          <span
            class="status-dot {$dashboard.overview?.running ? 'healthy' : 'warning'}"
            title={$dashboard.overview?.running ? 'Running' : 'Connecting'}
          ></span>
        {/if}
      </div>

      {#if !collapsed}
        <span class="nav-section-label">WORKSPACE</span>
      {/if}

      <nav>
        {#each navigation as item (item.id)}
          <a
            href="#/{item.id}"
            aria-label={item.label}
            class:active={route === item.id}
            aria-current={route === item.id ? 'page' : undefined}
            title={collapsed ? item.label : undefined}
          >
            <item.icon size={18} strokeWidth={1.6} />
            {#if !collapsed}
              <span>{item.label}</span>
              <kbd>{item.key}</kbd>
            {/if}
          </a>
        {/each}
      </nav>

      <div class="sidebar-bottom">
        {#if !collapsed}
          <div class="sidebar-system">
            <span
              class="status-dot {$dashboard.status === 'connected' ? 'healthy' : 'warning'}"
            ></span>
            <span>
              {$dashboard.status === 'connected'
                ? 'Connected to instance'
                : $dashboard.status === 'loading'
                  ? 'Connecting to instance'
                  : 'Connection interrupted'}
            </span>
          </div>
        {/if}

        <button class="sidebar-action" onclick={() => void showHelp()} title="Help and shortcuts">
          <CircleHelp size={17} />
          {#if !collapsed}
            <span>Help & shortcuts</span>
            <kbd>?</kbd>
          {/if}
        </button>

        <button
          class="sidebar-action"
          onclick={toggleTheme}
          aria-label={theme === 'dark' ? 'Switch to light theme' : 'Switch to dark theme'}
          title={theme === 'dark' ? 'Light theme' : 'Dark theme'}
        >
          {#if theme === 'dark'}
            <Sun size={17} />
          {:else}
            <Moon size={17} />
          {/if}
          {#if !collapsed}
            <span>
              {theme === 'dark' ? 'Light appearance' : 'Dark appearance'}
            </span>
          {/if}
        </button>

        <div class="operator">
          <span class="operator-avatar">L</span>
          {#if !collapsed}
            <span>
              <strong>Operator</strong>
              <small>Admin access</small>
            </span>
          {/if}
          <button
            class="icon-button subtle"
            aria-label="Sign out"
            title="Sign out"
            onclick={() => signOut()}
          >
            <LogOut size={16} />
          </button>
        </div>
      </div>
    </aside>

    <div class="main-shell">
      <header class="topbar">
        <div class="breadcrumb">
          <span class="breadcrumb-brand">Workspace</span>
          <ChevronRight size={13} />
          <span>{currentLabel}</span>
        </div>
        <div class="topbar-right">
          <span class="instance-chip">
            <span class="status-dot accent"></span>
            Loom instance
          </span>
          <span class="topbar-divider"></span>
          <button
            class="icon-button subtle"
            aria-label="Open help and keyboard shortcuts"
            onclick={() => void showHelp()}
          >
            <CircleHelp size={17} />
          </button>
        </div>
      </header>

      <main id="main" class="main-content" tabindex="-1">
        {#if $dashboard.error}
          <div class="connection-banner" role="status">
            <TriangleAlert size={17} />
            <span>{$dashboard.error}</span>
          </div>
        {/if}

        {#if route === 'queries'}
          <Queries
            queries={$liveQueries.queries}
            status={$liveQueries.status}
            dropped={$liveQueries.dropped}
            notice={$liveQueries.notice}
            onSelect={(query) => (selected = query)}
          />
        {:else if route === 'backends'}
          <Backends overview={$dashboard.overview} />
        {:else}
          <Overview
            state={$dashboard}
            queries={$liveQueries.queries}
            queryStatus={$liveQueries.status}
            onSelect={(query) => (selected = query)}
          />
        {/if}
      </main>

      <footer class="app-footer">
        <span class="footer-brand">loom.</span>
        <span>One binary. Total database visibility.</span>
        <span class="footer-shortcut">
          Press <kbd>?</kbd>
          for shortcuts
        </span>
      </footer>
    </div>
  </div>
{/if}

{#if selected}
  <QueryDrawer query={selected} onClose={() => (selected = null)} />
{/if}

{#if help}
  <dialog
    aria-labelledby="help-title"
    class="help-dialog"
    bind:this={helpDialog}
    onclose={() => (help = false)}
  >
    <header>
      <span class="eyebrow">A LITTLE GUIDANCE</span>
      <button class="icon-button" aria-label="Close help" onclick={() => (help = false)}>
        <X size={18} />
      </button>
    </header>

    <h2 id="help-title">Built for a clearer picture.</h2>
    <p class="text-muted">A few shortcuts to keep you in the flow.</p>

    <dl class="shortcut-list">
      <div>
        <dt>Open overview</dt>
        <dd><kbd>1</kbd></dd>
      </div>
      <div>
        <dt>Open queries</dt>
        <dd><kbd>2</kbd></dd>
      </div>
      <div>
        <dt>Open backends</dt>
        <dd><kbd>3</kbd></dd>
      </div>
      <div>
        <dt>Search query fingerprints</dt>
        <dd><kbd>/</kbd></dd>
      </div>
      <div>
        <dt>Help & shortcuts</dt>
        <dd><kbd>?</kbd></dd>
      </div>
    </dl>

    <div class="help-note">
      <ShieldCheck size={18} />
      <p>
        Queries are normalized to remove literals. Charts reflect measurements collected while this
        page is open; latency summaries cover retained history.
      </p>
    </div>
  </dialog>
{/if}

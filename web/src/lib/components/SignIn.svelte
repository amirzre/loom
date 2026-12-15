<script lang="ts">
  import {
    ArrowRight,
    KeyRound,
    Eye,
    EyeOff,
    ShieldCheck,
    Activity,
    Database,
  } from '@lucide/svelte';
  import { api, ApiError } from '../api/client';
  import Brand from './Brand.svelte';

  let { onConnect, notice = '' }: { onConnect: () => void; notice?: string } = $props();

  let token = $state('');
  let reveal = $state(false);
  let busy = $state(false);
  let error = $state('');

  async function submit(event: SubmitEvent): Promise<void> {
    event.preventDefault();
    busy = true;
    error = '';

    try {
      await api.signIn(token);
      token = '';
      onConnect();
    } catch (caught) {
      error =
        caught instanceof ApiError
          ? caught.message
          : 'The instance is unreachable. Check your connection and try again.';
    } finally {
      busy = false;
    }
  }
</script>

<div class="sign-in-shell">
  <header class="sign-in-top">
    <Brand />
    <span class="eyebrow">TOTAL DATABASE VISIBILITY</span>
  </header>

  <main class="sign-in-main">
    <div class="sign-in-intro">
      <span class="connection-label">
        <span class="status-dot accent"></span>
        YOUR DATABASE. IN FOCUS.
      </span>
      <h1>
        Clarity at every
        <br />
        connection.
      </h1>
      <p>
        A clear view of the queries, connections, and performance that keep your applications
        running.
      </p>
      <div class="sign-in-promises">
        <span><Activity size={16} />Query intelligence</span>
        <span><Database size={16} />Connection visibility</span>
      </div>
    </div>

    <section class="sign-in-card">
      <div class="sign-in-key"><KeyRound size={22} strokeWidth={1.5} /></div>
      <h2>Connect to Loom</h2>
      <p>Sign in to your instance’s dashboard.</p>

      <form onsubmit={submit}>
        <label for="access-token">Admin access token</label>
        <div class="token-field">
          <input
            id="access-token"
            type={reveal ? 'text' : 'password'}
            bind:value={token}
            required
            maxlength="72"
            autocomplete="off"
            spellcheck="false"
            placeholder="Enter your access token"
            aria-describedby="token-help"
            disabled={busy}
          />
          <button
            type="button"
            class="icon-button subtle"
            onclick={() => (reveal = !reveal)}
            aria-label={reveal ? 'Hide token' : 'Show token'}
          >
            {#if reveal}
              <EyeOff size={17} />
            {:else}
              <Eye size={17} />
            {/if}
          </button>
        </div>
        <p id="token-help" class="field-help">Use the admin token configured for this instance.</p>

        {#if error}
          <p class="form-error" role="alert">{error}</p>
        {:else if notice}
          <p class="form-notice" role="status">{notice}</p>
        {/if}

        <button class="primary-button connect-button" disabled={busy} type="submit">
          {busy ? 'Connecting…' : 'Open dashboard'}<ArrowRight size={16} />
        </button>
      </form>

      <div class="secure-note">
        <ShieldCheck size={15} />
        <span>Your token stays in memory and is cleared when you sign out or close this page.</span>
      </div>
    </section>
  </main>

  <footer class="sign-in-footer">
    <span>One binary. Zero code changes.</span>
    <span>Built for the people behind the queries.</span>
  </footer>
</div>

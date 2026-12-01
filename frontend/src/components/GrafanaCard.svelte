<!--
  A `grafana` link card that names an alert rule or a dashboard, with what Grafana says about it now: a rule's state,
  or that a dashboard is still there. A card about something that has gone says so, which is drift of its own kind.

  Everything shown here came from the integration and is drawn as plain text.
-->
<script lang="ts">
  import { api } from '../lib/api';
  import type { Card } from '../lib/api';
  import { answered, instances, place, since, stateLabel, tone } from '../lib/grafana';
  import type { Status } from '../lib/grafana';
  import { session } from '../lib/session.svelte';

  let { card }: { card: Card } = $props();

  let status = $state<Status | null>(null);

  const kind = $derived(card.alert ? 'alert' : 'dashboard');
  const uid = $derived(card.alert || card.dashboard);

  // Not reactive: only there to tell a reload the reader asked for from everything else.
  let askedAt = session.flagEpoch;

  // Asked again whenever the card is (a new step), and afresh on ⌘R.
  $effect(() => {
    const what = kind;
    const which = uid;
    const epoch = session.flagEpoch;
    const fresh = epoch !== askedAt;
    askedAt = epoch;

    let stale = false;
    status = null;
    api
      .grafanaStatus(session.path, what, which, fresh)
      .then((answer) => {
        if (!stale) {
          status = answer;
        }
      })
      .catch(() => {
        if (!stale) {
          status = unknown(what, 'Docent could not ask');
        }
      });
    return () => {
      stale = true;
    };
  });

  function unknown(what: string, reason: string): Status {
    return {
      state: 'unavailable',
      reason,
      kind: what,
      title: '',
      folder: '',
      group: '',
      url: '',
      summary: '',
      problem: '',
      since: '',
      evaluated: '',
      labels: [],
      firing: 0,
      pending: 0,
    };
  }

  // The tour's own link wins: it may carry variables or a time range Grafana's plain one doesn't.
  const url = $derived(card.url || status?.url || '');
  const where = $derived(status ? place(status) : '');
  const active = $derived(status ? instances(status) : '');
  const when = $derived(status ? since(status, new Date()) : '');
  const noun = $derived(kind === 'alert' ? 'alert rule' : 'dashboard');
  const labels = $derived(status?.labels ?? []);

  function open(): void {
    if (url) {
      void api.openExternal(url);
    }
  }
</script>

<div class="grafana-card" data-state={status?.state ?? 'loading'} data-kind={kind}>
  <div class="head">
    <span class="title">{card.title}</span>
    <span class="type">{kind}</span>
    <button class="out" disabled={!url} onclick={open} title={url}>Grafana ↗</button>
  </div>
  <code class="key">{uid}</code>
  {#if card.description}<p class="about">{card.description}</p>{/if}

  {#if !status}
    <div class="panel ghost" role="status" aria-label="Checking with Grafana"></div>
  {:else if status.state === 'not-found'}
    <p class="banner red" role="status">
      <strong>Not found.</strong> Grafana has no {noun} with this UID that the token can see. It may have been removed since
      this step was written.
    </p>
  {:else if status.state === 'no-token' || status.state === 'disabled'}
    <p class="banner muted" role="status">
      {status.reason || 'Grafana has no token, so there is no status to show.'}
    </p>
  {:else if !answered(status)}
    <p class="banner amber" role="status"><strong>Status unavailable.</strong> {status.reason}</p>
  {:else}
    <div class="panel">
      <div class="line" role="status">
        <span class="state {tone(status.state)}"><span class="dot"></span>{stateLabel(status.state)}</span>
        {#if when}<span class="gist">{when}</span>{/if}
        {#if active}<span class="gist">{active}</span>{/if}
        {#if status.title && status.title !== card.title}<span class="name">{status.title}</span>{/if}
      </div>
      {#if status.summary}<p class="summary">{status.summary}</p>{/if}
      {#if status.problem}<p class="summary red">{status.problem}</p>{/if}
      {#if where || labels.length > 0}
        <div class="line meta">
          {#if where}<span class="place">{where}</span>{/if}
          {#each labels as label (label.name)}
            <span class="label">{label.name}={label.value}</span>
          {/each}
        </div>
      {/if}
    </div>
  {/if}
</div>

<style>
  .grafana-card {
    display: flex;
    flex-direction: column;
    gap: 8px;
    padding: 12px 13px;
    border: 1px solid var(--border);
    border-radius: 10px;
    background: var(--raised);
    font-family: var(--sans);
    font-size: 13px;
    line-height: 1.5;
    color: var(--text);
  }

  .head {
    display: flex;
    align-items: baseline;
    gap: 8px;
  }

  .title {
    font-weight: 600;
    font-size: 14px;
  }

  .type {
    font-size: 11px;
    padding: 0 6px;
    border-radius: 4px;
    background: var(--accent-soft);
    color: var(--accent);
    white-space: nowrap;
  }

  .out {
    margin-left: auto;
    border: 0;
    background: none;
    color: var(--muted);
    font-size: 11.5px;
    white-space: nowrap;
    padding: 0;
  }

  .out:hover:not(:disabled) {
    color: var(--accent);
  }

  .out:disabled {
    visibility: hidden;
  }

  .key {
    margin-top: -8px;
    font-family: var(--mono);
    font-size: 11.5px;
    color: var(--muted);
  }

  .about {
    margin: 0;
    color: var(--muted);
  }

  .panel {
    border: 1px solid var(--border);
    border-radius: 8px;
    padding: 8px 10px;
    display: flex;
    flex-direction: column;
    gap: 6px;
  }

  .panel.ghost {
    height: 40px;
    background: var(--border);
    animation: grafana-pulse 1s ease-in-out infinite;
  }

  @keyframes grafana-pulse {
    50% {
      opacity: 0.4;
    }
  }

  @media (prefers-reduced-motion: reduce) {
    .panel.ghost {
      animation: none;
    }
  }

  .line {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 4px 9px;
  }

  .state {
    display: inline-flex;
    align-items: center;
    gap: 5px;
    font-weight: 700;
  }

  .dot {
    width: 8px;
    height: 8px;
    border-radius: 50%;
    background: currentColor;
  }

  .gist,
  .name {
    color: var(--muted);
  }

  .summary {
    margin: 0;
    overflow-wrap: anywhere;
  }

  .meta {
    font-size: 11.5px;
    color: var(--muted);
  }

  .label {
    font-family: var(--mono);
    font-size: 11px;
    padding: 0 5px;
    border-radius: 4px;
    background: var(--hover);
    overflow-wrap: anywhere;
  }

  .banner {
    margin: 0;
    font-size: 12.5px;
  }

  .green {
    color: var(--green);
  }

  .amber {
    color: var(--amber);
  }

  .red {
    color: var(--red);
  }

  .muted {
    color: var(--muted);
  }
</style>

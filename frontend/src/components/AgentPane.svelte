<script lang="ts">
  // A terminal, docked under the tour, running an agent the reader can ask about it. The agent is a program of
  // the reader's own (Claude Code, OpenCode, one from their config): Docent only draws its terminal. xterm.js is
  // loaded when the pane is first shown.
  import { onDestroy, tick } from 'svelte';
  import type { FitAddon } from '@xterm/addon-fit';
  import type { Terminal } from '@xterm/xterm';
  import { session } from '../lib/session.svelte';

  const MIN_HEIGHT = 140;

  let holder: HTMLDivElement | undefined = $state();
  let startButton: HTMLButtonElement | undefined = $state();
  let height = $state(320);
  let terminal: Terminal | undefined;
  let fit: FitAddon | undefined;
  /** Whether anything has been run here, so there is output worth keeping on screen. */
  let used = $state(false);
  /** Whether the terminal is there to start an agent in. Until it is, there is nothing to take the keyboard. */
  let mounted = $state(false);
  let observer: ResizeObserver | undefined;
  const dark = window.matchMedia('(prefers-color-scheme: dark)');

  const picked = $derived(session.agents.find((agent) => agent.id === session.agentChoice));
  const running = $derived(session.agentSession !== null);
  const shown = $derived(session.agentSession?.agent ?? picked);

  function theme(): Record<string, string> {
    const css = getComputedStyle(document.documentElement);
    const color = (name: string): string => css.getPropertyValue(name).trim();
    return {
      background: color('--bg'),
      foreground: color('--text'),
      cursor: color('--accent'),
      cursorAccent: color('--bg'),
      selectionBackground: color('--accent-soft'),
    };
  }

  function retheme(): void {
    if (terminal) {
      terminal.options.theme = theme();
    }
  }

  function refit(): void {
    // Hidden, the pane has no size to fit to.
    if (fit && holder && holder.clientHeight > 0) {
      fit.fit();
    }
  }

  async function mount(into: HTMLDivElement): Promise<void> {
    const [{ Terminal }, { FitAddon }] = await Promise.all([
      import('@xterm/xterm'),
      import('@xterm/addon-fit'),
      import('@xterm/xterm/css/xterm.css'),
    ]);
    if (terminal || !into.isConnected) {
      return;
    }

    terminal = new Terminal({
      fontFamily: getComputedStyle(document.documentElement).getPropertyValue('--mono'),
      fontSize: 12.5,
      cursorBlink: true,
      macOptionIsMeta: true,
      scrollback: 5000,
      theme: theme(),
    });
    fit = new FitAddon();
    terminal.loadAddon(fit);
    terminal.open(into);
    refit();

    // Ctrl-` belongs to the app, which hides the pane with it: the agent never sees it.
    terminal.attachCustomKeyEventHandler((event) => !(event.ctrlKey && event.key === '`'));
    terminal.onData((data) => session.typeToAgent(data));
    terminal.onResize(({ cols, rows }) => session.resizeAgent(cols, rows));

    observer = new ResizeObserver(() => requestAnimationFrame(refit));
    observer.observe(into);
    dark.addEventListener('change', retheme);

    session.attachAgent((data) => terminal?.write(data));
    mounted = true;
  }

  $effect(() => {
    if (holder && session.agentShown && !terminal) {
      void mount(holder);
    }
  });

  // The keyboard goes to the pane whenever the session says so: on showing it, on Start, on Ask. With an agent
  // running that means its terminal. Without one it means the Start button, so the tour's keys still work.
  $effect(() => {
    if (session.agentFocus > 0 && session.agentShown && mounted) {
      // Effects run once the pane is on screen, so the focus can move now. Waiting a frame would leave the
      // reader's next keys with the tour.
      if (session.agentSession !== null) {
        terminal?.focus();
      } else {
        startButton?.focus();
      }
      requestAnimationFrame(refit);
    }
  });

  onDestroy(() => {
    session.attachAgent(null);
    observer?.disconnect();
    dark.removeEventListener('change', retheme);
    terminal?.dispose();
  });

  async function start(): Promise<void> {
    used = true;
    terminal?.reset();
    // The terminal takes the keyboard before the agent is up, so nothing typed in between is taken for the tour's keys.
    await tick();
    refit();
    terminal?.focus();
    await session.startAgent(terminal?.cols ?? 80, terminal?.rows ?? 24);
  }

  function ask(): void {
    // At once, not on the next frame: the reader's next key is the rest of the question.
    terminal?.focus();
    session.askAboutStep();
  }

  function drag(event: PointerEvent): void {
    const handle = event.currentTarget as HTMLElement;
    const from = event.clientY;
    const was = height;
    handle.setPointerCapture(event.pointerId);

    const move = (moved: PointerEvent): void => {
      height = Math.max(MIN_HEIGHT, Math.min(window.innerHeight * 0.75, was + from - moved.clientY));
    };
    const done = (): void => {
      handle.removeEventListener('pointermove', move);
      handle.removeEventListener('pointerup', done);
      handle.removeEventListener('pointercancel', done);
    };
    handle.addEventListener('pointermove', move);
    handle.addEventListener('pointerup', done);
    handle.addEventListener('pointercancel', done);
  }
</script>

<section class="agent" style:height={`${height}px`} hidden={!session.agentShown} aria-label="Ask an agent">
  <div class="grip" onpointerdown={drag} role="separator" aria-orientation="horizontal"></div>

  <header>
    <span class="label">Ask</span>
    {#if session.agents.length > 0}
      <select bind:value={session.agentChoice} disabled={running || session.agentStarting} aria-label="Agent">
        {#each session.agents as agent (agent.id)}
          <option value={agent.id}>{agent.name}{agent.restricted ? '' : ' (custom)'}</option>
        {/each}
      </select>
      {#if running}
        <button onclick={() => session.stopAgent()}>Stop</button>
      {:else}
        <button
          class="primary"
          bind:this={startButton}
          onclick={start}
          disabled={session.agentStarting || !picked || !mounted}
        >
          {used ? 'Start again' : 'Start'}
        </button>
      {/if}
      {#if shown && (running || used)}
        {#if shown.restricted}
          <span
            class="badge green"
            title="Docent started it with only the tools that read: it can't change a file, run a command or fetch a page."
          >
            Read-only
          </span>
        {:else}
          <span
            class="badge amber"
            title="This agent comes from your config. What it can do is up to the command you gave it."
          >
            Not restricted by Docent
          </span>
        {/if}
      {/if}
      {#if running && session.agentStale}
        <span
          class="badge amber"
          title="The agent was given the tour as it was when it started. Stop it and start again to give it the tour as it is now."
        >
          The tour has changed since
        </span>
      {/if}
    {/if}
    <span class="spacer"></span>
    {#if running}
      <button onclick={ask} title="Start a question about the step on screen"> Ask about this step </button>
    {/if}
    <button
      onclick={() => session.copyContext()}
      title="Copy the tour as one document to paste into any LLM: what `docent context` prints"
    >
      Copy as context
    </button>
    <button class="close" onclick={() => session.toggleAgent(false)} aria-label="Hide" title="Hide (⌃`)">×</button>
  </header>

  <div class="body">
    <div class="terminal" bind:this={holder} hidden={!used}></div>

    {#if !used}
      <div class="intro">
        {#if session.agents.length === 0}
          <h2>No agent found</h2>
          <p>
            Docent looks for Claude Code (<code>claude</code>) and OpenCode (<code>opencode</code>) on your PATH, and
            for agents you define under <code>agents.custom</code> in <code>~/.config/docent/config.json</code>.
          </p>
          <p>Without one, <b>Copy as context</b> puts this tour on the clipboard to paste into any LLM.</p>
        {:else if picked?.restricted}
          <h2>Ask {picked.name} about this tour</h2>
          <p>
            <b>Start</b> runs {picked.name} here with the tour in hand: what each step says and the code it shows. It can
            read the code and nothing else. It can't change a file, run a command or fetch a page.
          </p>
          <p>Nothing is sent anywhere until you start it, and then it is {picked.name} that sends it.</p>
        {:else if picked}
          <h2>Ask {picked.name} about this tour</h2>
          <p>
            <b>Start</b> runs <code>{picked.name}</code> from your config with the tour in hand. Docent doesn't restrict it:
            what it can do is up to the command you gave it, and it will be reading a tour someone else may have written.
          </p>
        {/if}
      </div>
    {/if}
  </div>
</section>

<style>
  .agent {
    flex: none;
    position: relative;
    display: flex;
    flex-direction: column;
    min-height: 0;
    border-top: 1px solid var(--border);
    background: var(--bg);
  }

  .agent[hidden] {
    display: none;
  }

  .grip {
    position: absolute;
    top: -3px;
    left: 0;
    right: 0;
    height: 6px;
    cursor: row-resize;
    z-index: 1;
  }

  header {
    flex: none;
    display: flex;
    align-items: center;
    gap: 8px;
    height: 34px;
    padding: 0 10px 0 14px;
    border-bottom: 1px solid var(--border);
    background: var(--panel);
    font-size: 12px;
  }

  .label {
    font-weight: 650;
    color: var(--muted);
  }

  .spacer {
    flex: 1;
  }

  select,
  button {
    font: inherit;
    font-size: 12px;
    color: var(--text);
    background: var(--raised);
    border: 1px solid var(--border);
    border-radius: 6px;
    padding: 2px 9px;
  }

  button:hover:not(:disabled) {
    background: var(--hover);
  }

  button:disabled,
  select:disabled {
    color: var(--faint);
  }

  button.primary {
    background: var(--accent-soft);
    border-color: var(--accent);
  }

  button.close {
    border-color: transparent;
    background: none;
    color: var(--muted);
    font-size: 15px;
    line-height: 1;
    padding: 2px 6px;
  }

  .badge {
    font-size: 11px;
    font-weight: 600;
    padding: 2px 8px;
    border-radius: 999px;
    white-space: nowrap;
  }

  .badge.green {
    background: var(--green-soft);
    color: var(--green);
  }

  .badge.amber {
    background: var(--amber-soft);
    color: var(--amber);
  }

  .body {
    flex: 1;
    min-height: 0;
    position: relative;
  }

  .terminal {
    position: absolute;
    inset: 6px 4px 4px 10px;
  }

  .terminal[hidden] {
    visibility: hidden;
    display: block;
  }

  .intro {
    position: absolute;
    inset: 0;
    overflow-y: auto;
    padding: 18px 22px;
    max-width: 640px;
    color: var(--muted);
    font-size: 13px;
  }

  .intro h2 {
    margin: 0 0 6px;
    font-size: 14px;
    font-weight: 650;
    color: var(--text);
  }

  .intro p {
    margin: 0 0 8px;
  }

  .intro code {
    font-family: var(--mono);
    font-size: 12px;
  }
</style>

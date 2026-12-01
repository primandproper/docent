// What a Grafana card says, worked out from the status Go read. Kept apart from the component so it can be tested.
import type { Status } from '../../bindings/github.com/primandproper/docent/internal/grafana';

export type { Status };

/** The states in which Grafana answered about an alert rule. */
const ALERT_STATES = ['firing', 'pending', 'recovering', 'normal', 'paused', 'nodata', 'error'];

/** Whether Grafana answered: the rule or dashboard is there, and this is what it is doing. */
export function answered(status: Status): boolean {
  return status.state === 'found' || ALERT_STATES.includes(status.state);
}

/** The word a card leads with. */
export function stateLabel(state: string): string {
  switch (state) {
    case 'firing':
      return 'Firing';
    case 'pending':
      return 'Pending';
    case 'recovering':
      return 'Recovering';
    case 'normal':
      return 'Normal';
    case 'paused':
      return 'Paused';
    case 'nodata':
      return 'No data';
    case 'error':
      return 'Error';
    case 'found':
      return 'Found';
    default:
      return state;
  }
}

/** The colour a state is drawn in: red for trouble, amber for not quite, green for fine, muted for not saying. */
export function tone(state: string): 'red' | 'amber' | 'green' | 'muted' {
  switch (state) {
    case 'firing':
    case 'error':
      return 'red';
    case 'pending':
    case 'recovering':
    case 'nodata':
      return 'amber';
    case 'normal':
    case 'found':
      return 'green';
    default:
      return 'muted';
  }
}

/** Where the rule or dashboard lives: its folder, and for a rule its group. */
export function place(status: Status): string {
  return [status.folder, status.group].filter(Boolean).join(' › ');
}

/** How many of a rule's instances are in each state, in words, or '' when none are active. */
export function instances(status: Status): string {
  const parts: string[] = [];
  if (status.firing > 0) {
    parts.push(`${status.firing} firing`);
  }
  if (status.pending > 0) {
    parts.push(`${status.pending} pending`);
  }
  return parts.join(', ');
}

/**
 * How long ago a moment was, roughly: "just now", "12 minutes", "3 hours", "5 days". Empty for no moment, or one
 * that hasn't happened yet.
 */
export function ago(moment: string, now: Date): string {
  const at = Date.parse(moment);
  if (!moment || Number.isNaN(at)) {
    return '';
  }

  const minutes = Math.floor((now.getTime() - at) / 60_000);
  if (minutes < 0) {
    return '';
  }
  if (minutes < 1) {
    return 'just now';
  }
  if (minutes < 60) {
    return plural(minutes, 'minute');
  }
  if (minutes < 60 * 48) {
    return plural(Math.floor(minutes / 60), 'hour');
  }
  return plural(Math.floor(minutes / (60 * 24)), 'day');
}

function plural(count: number, unit: string): string {
  return `${count} ${unit}${count === 1 ? '' : 's'}`;
}

/** What a rule's state has been true since, in words: "for 3 hours", or '' when that isn't known. */
export function since(status: Status, now: Date): string {
  if (!['firing', 'pending', 'recovering'].includes(status.state)) {
    return '';
  }

  const span = ago(status.since, now);
  if (!span) {
    return '';
  }
  return span === 'just now' ? span : `for ${span}`;
}

import { describe, expect, it } from 'vitest';
import { ago, answered, instances, place, since, stateLabel, tone } from './grafana';
import type { Status } from './grafana';

function status(over: Partial<Status>): Status {
  return {
    state: 'normal',
    reason: '',
    kind: 'alert',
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
    ...over,
  };
}

const now = new Date('2026-11-30T12:00:00Z');

describe('a Grafana card', () => {
  it('knows an answer from a failure to find out', () => {
    for (const state of ['firing', 'pending', 'recovering', 'normal', 'paused', 'nodata', 'error', 'found']) {
      expect(answered(status({ state }))).toBe(true);
    }
    for (const state of ['not-found', 'unavailable', 'no-token', 'disabled']) {
      expect(answered(status({ state }))).toBe(false);
    }
  });

  it('names each state and gives it a colour', () => {
    expect(stateLabel('nodata')).toBe('No data');
    expect(stateLabel('firing')).toBe('Firing');
    expect(tone('firing')).toBe('red');
    expect(tone('error')).toBe('red');
    expect(tone('pending')).toBe('amber');
    expect(tone('normal')).toBe('green');
    expect(tone('found')).toBe('green');
    expect(tone('paused')).toBe('muted');
  });

  it('says where a rule lives and how many instances are active', () => {
    expect(place(status({ folder: 'Catalog', group: 'items' }))).toBe('Catalog › items');
    expect(place(status({ folder: 'Catalog' }))).toBe('Catalog');
    expect(place(status({}))).toBe('');
    expect(instances(status({ firing: 2, pending: 1 }))).toBe('2 firing, 1 pending');
    expect(instances(status({ pending: 1 }))).toBe('1 pending');
    expect(instances(status({}))).toBe('');
  });

  it('says how long ago, roughly', () => {
    expect(ago('2026-11-30T11:59:40Z', now)).toBe('just now');
    expect(ago('2026-11-30T11:59:00Z', now)).toBe('1 minute');
    expect(ago('2026-11-30T11:15:00Z', now)).toBe('45 minutes');
    expect(ago('2026-11-30T08:15:00Z', now)).toBe('3 hours');
    expect(ago('2026-11-25T12:00:00Z', now)).toBe('5 days');
    expect(ago('', now)).toBe('');
    expect(ago('not a time', now)).toBe('');
    expect(ago('2026-12-01T12:00:00Z', now)).toBe('');
  });

  it('only says since when for a rule that is active', () => {
    expect(since(status({ state: 'firing', since: '2026-11-30T08:15:00Z' }), now)).toBe('for 3 hours');
    expect(since(status({ state: 'pending', since: '2026-11-30T11:59:50Z' }), now)).toBe('just now');
    expect(since(status({ state: 'normal', since: '2026-11-30T08:15:00Z' }), now)).toBe('');
    expect(since(status({ state: 'firing' }), now)).toBe('');
  });
});

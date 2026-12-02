import { describe, expect, it } from 'vitest';
import type { Plan } from './api';
import { isMarked, planLabel, planProblem, rowOfLine, rowsOf } from './plan';

function plan(over: Partial<Plan>): Plan {
  return {
    change: 'emit',
    title: 'Emit events',
    landed: '',
    base: 'tip',
    problem: '',
    detail: '',
    side: 'after',
    from: '',
    marks: [],
    ghosts: [],
    created: false,
    deleted: false,
    ...over,
  } as Plan;
}

describe('rowsOf', () => {
  it('draws ghosts above the line they name', () => {
    const rows = rowsOf(3, [{ at: 2, lines: ['old a', 'old b'] }]);
    expect(rows).toEqual([
      { line: 1, ghost: null },
      { line: 2, ghost: 'old a' },
      { line: 2, ghost: 'old b' },
      { line: 2, ghost: null },
      { line: 3, ghost: null },
    ]);
    expect(rowOfLine(rows, 2)).toBe(3);
    expect(rowOfLine(rows, 3)).toBe(4);
  });

  it('draws ghosts past the last line at the end', () => {
    const rows = rowsOf(1, [{ at: 2, lines: ['gone'] }]);
    expect(rows).toEqual([
      { line: 1, ghost: null },
      { line: 2, ghost: 'gone' },
    ]);
  });

  it('is the file itself without ghosts', () => {
    expect(rowOfLine(null, 7)).toBe(6);
    expect(rowsOf(2, [])).toHaveLength(2);
  });
});

describe('isMarked', () => {
  it('covers each span, ends included', () => {
    const marks = [
      { start: 2, end: 3 },
      { start: 7, end: 7 },
    ];
    expect([1, 2, 3, 4, 7].map((line) => isMarked(marks, line))).toEqual([false, true, true, false, true]);
  });
});

describe('planLabel', () => {
  it('says what the code shown is', () => {
    expect(planLabel(plan({}))).toBe('planned · emit');
    expect(planLabel(plan({ created: true }))).toBe('new file · emit');
    expect(planLabel(plan({ deleted: true, side: 'before' }))).toBe('deleted · emit');
    expect(planLabel(plan({ side: 'before' }))).toBe('before · emit');
    expect(planLabel(plan({ side: '' }))).toBe('emit');
  });
});

describe('planProblem', () => {
  it('is quiet for a change that applies', () => {
    expect(planProblem(plan({}))).toBeNull();
    expect(planProblem(plan({ problem: 'plan-stale' as Plan['problem'] }))?.tone).toBe('amber');
    expect(planProblem(plan({ problem: 'plan-patch-conflict' as Plan['problem'] }))?.tone).toBe('red');
  });
});

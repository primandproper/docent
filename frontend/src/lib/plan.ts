// How a step of a plan lays its change out in the code pane: the lines the
// change touches are marked, and the other side's lines are drawn among them
// as ghosts, rows that aren't part of the file being shown.
import type { Ghost, Plan, Span } from './api';

/** One row of the code pane. */
export interface Row {
  /** The file line the row shows, counting from 1; for a ghost, the line it is drawn above. */
  line: number;
  /** A ghost's text, or null for a line of the file. */
  ghost: string | null;
}

/** The rows of a file of lineCount lines with ghosts drawn among them. */
export function rowsOf(lineCount: number, ghosts: Ghost[]): Row[] {
  const sorted = [...ghosts].sort((a, b) => a.at - b.at);
  const rows: Row[] = [];
  let next = 0;

  for (let line = 1; line <= lineCount + 1; line++) {
    while (next < sorted.length && (sorted[next].at <= line || line > lineCount)) {
      for (const text of sorted[next].lines ?? []) {
        rows.push({ line: Math.min(line, lineCount + 1), ghost: text });
      }
      next++;
    }
    if (line <= lineCount) {
      rows.push({ line, ghost: null });
    }
  }

  return rows;
}

/** The index of the row that shows a file line. */
export function rowOfLine(rows: Row[] | null, line: number): number {
  if (!rows) {
    return line - 1;
  }
  const at = rows.findIndex((row) => row.ghost === null && row.line === line);
  return at < 0 ? Math.max(0, line - 1) : at;
}

/** Whether a file line is one the change adds or removes. */
export function isMarked(marks: Span[], line: number): boolean {
  return marks.some((mark) => line >= mark.start && line <= mark.end);
}

/** What a step's plan chip says about the code being shown. */
export function planLabel(plan: Plan): string {
  if (plan.side === '') {
    return plan.change;
  }
  if (plan.created) {
    return `new file · ${plan.change}`;
  }
  if (plan.deleted) {
    return `deleted · ${plan.change}`;
  }
  return `${plan.side === 'before' ? 'before' : 'planned'} · ${plan.change}`;
}

/** The longer explanation behind the chip. */
export function planTitle(plan: Plan): string {
  const name = plan.title || plan.change;
  if (plan.side === '') {
    return `${name}: this file isn't changed by the plan, so it is shown as it is.`;
  }
  if (plan.created) {
    return `${name}: this file doesn't exist yet. The change would create it.`;
  }
  if (plan.deleted) {
    return `${name}: the change would delete this file. It is shown as it is now.`;
  }
  if (plan.side === 'before') {
    return `${name}: the code as it is before the change. What the change removes is marked.`;
  }
  return `${name}: the code as the change would leave it. None of it has been written.`;
}

/** The badge for a change that doesn't apply cleanly, or '' when it does. */
export function planProblem(plan: Plan): { text: string; tone: 'amber' | 'red' } | null {
  switch (plan.problem as string) {
    case '':
      return null;
    case 'plan-stale':
      return { text: 'Plan is stale', tone: 'amber' };
    default:
      return { text: "Plan doesn't apply", tone: 'red' };
  }
}

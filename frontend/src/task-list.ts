type Person = { id: string; name: string };
type By = Person & { kind: 'person' | 'agent' };
export type Task = {
  id: string; text: string; person?: Person; agent?: string; revision: number;
  waits_for: string[]; open_waits: string[]; added_by: By; finished_by?: By;
  state: 'ready' | 'waiting' | 'done' | 'skipped' | 'running' | 'queued' | 'failed' | 'canceled' | 'needs_answer' | 'need_attention';
  retried?: boolean;
  runs?: { job_id: string; state: string; wait_reason?: string }[];
};
export type TaskList = { tasks: Task[]; wait_reason?: string };
export type Access = { me?: string; edit: boolean; locked: boolean };
export type Action = 'edit' | 'when' | 'up' | 'down' | 'complete' | 'skip' | 'remove' | 'reopen' | 'retry';
export type Change = { text?: string; person?: string; agent?: string; waits_for?: string[]; above?: string; below?: string; issue_version?: string };
export const taskLine = (text: string) => text.replace(/[\0\r\n\v\f\u0085\u2028\u2029]+/g, ' ');
export const finished = (t: Task) => t.state === 'done' || t.state === 'skipped';
export const mine = (t: Task, me?: string) => !!me && t.person?.id === me;

// Ordinary tasks have a standing and a run history. Build and Check carry the run state directly.
export function taskState(t: Task) {
  if (t.state !== 'ready' || !t.agent || t.retried) return t.state;
  const state = t.runs?.at(-1)?.state;
  return state === 'succeeded' || !state ? 'ready' : state;
}
export const active = (t: Task) => ['running', 'queued', 'needs_answer', 'need_attention'].includes(taskState(t));

export function taskActions(t: Task, tasks: Task[], { me, edit, locked }: Access): Action[] {
  if (locked) return [];
  if (!edit) {
    if (!mine(t, me)) return [];
    if (t.state === 'done' && t.finished_by?.kind === 'person' && t.finished_by.id === me) return ['reopen'];
    return t.state === 'ready' ? ['complete'] : [];
  }
  const actions: Action[] = finished(t) ? ['reopen'] : ['edit', 'when'];
  const i = tasks.findIndex(row => row.id === t.id);
  if (i > 0) actions.push('up');
  if (i < tasks.length - 1) actions.push('down');
  if (!finished(t)) {
    if (!t.open_waits.length) actions.push('complete');
    if (t.agent && taskState(t) === 'failed') actions.push('retry');
    actions.push('skip');
  }
  if (!t.runs?.length && !active(t)) actions.push('remove');
  return actions;
}

export function after(ids: string[], tasks: Pick<Task, 'id' | 'text'>[]) {
  if (!ids.length) return 'No wait';
  if (ids.length === 1) return `After ${tasks.find(t => t.id === ids[0])?.text ?? 'removed task'}`;
  return ids.length === 2 ? 'After both' : `After ${ids.length} tasks`;
}

type Waits = { id: string; waits_for: string[] };
// moveTask puts a task in another place. A task that waited for exactly the tasks above it, as it does when nobody
// chooses, waits for the ones above it now, unless a chosen wait would make a circle of it. Any other choice stays, and so
// do the waits of tasks that `keeps` names. Keep this the same as followPlace in internal/jobs/ticket_tasks.go.
export function moveTask<T extends Waits>(tasks: T[], from: number, to: number, keeps: (t: T) => boolean = () => false): T[] {
  const ids = (rows: T[]) => rows.map(t => t.id);
  const placed = new Set(tasks.filter((t, i) => !keeps(t) && t.waits_for.length === i && ids(tasks.slice(0, i)).every(id => t.waits_for.includes(id))).map(t => t.id));
  const rows = [...tasks];
  rows.splice(to, 0, ...rows.splice(from, 1));
  const waits = new Map(rows.map((t, i) => [t.id, placed.has(t.id) ? ids(rows.slice(0, i)).filter(id => t.waits_for.includes(id)) : t.waits_for]));
  const reaches = (id: string, target: string, seen = new Set<string>()): boolean => id === target
    || !seen.has(id) && !!seen.add(id) && (waits.get(id) ?? []).some(next => reaches(next, target, seen));
  rows.forEach((t, i) => {
    if (!placed.has(t.id)) return;
    const own = [...waits.get(t.id)!];
    for (const id of ids(rows.slice(0, i))) if (!own.includes(id) && !reaches(id, t.id)) own.push(id);
    waits.set(t.id, ids(rows).filter(id => own.includes(id)));
  });
  return rows.map(t => placed.has(t.id) ? { ...t, waits_for: waits.get(t.id)! } : t);
}

// openWaits are the open tasks that hold this one. A skipped task passes on what it waited for, as on the server.
export function openWaits(tasks: Pick<Task, 'id' | 'waits_for' | 'state'>[], task: Pick<Task, 'waits_for'>): string[] {
  const held = new Set<string>();
  const walk = (ids: string[]) => {
    for (const t of tasks) if (ids.includes(t.id) && t.state !== 'done' && !held.has(t.id)) { held.add(t.id); if (t.state === 'skipped') walk(t.waits_for); }
  };
  walk(task.waits_for);
  return tasks.filter(t => held.has(t.id) && t.state !== 'skipped').map(t => t.id);
}

export function taskGroups(tasks: Task[]) {
  const groups: { heading: string; tasks: Task[] }[] = [];
  function add(heading: string, rows: Task[]) {
    if (rows.length) groups.push({ heading, tasks: rows });
  }
  add('', tasks.filter(finished));
  const open = tasks.filter(t => !finished(t));
  add('', open.filter(t => taskState(t) === 'failed'));
  const now = open.filter(t => active(t) || (!t.agent && t.state === 'ready'));
  const ready = open.filter(t => !now.includes(t) && !t.open_waits.length && taskState(t) !== 'failed');
  add('Now', now);
  if (!now.length) add('First', ready.splice(0, 1));
  add('Next', ready);
  const waiting = new Map<string, Task[]>();
  for (const t of open) {
    if (!t.open_waits.length) continue;
    const key = JSON.stringify(t.open_waits);
    if (!waiting.has(key)) waiting.set(key, []);
    waiting.get(key)!.push(t);
  }
  for (const rows of waiting.values()) add(after(rows[0].open_waits, tasks), rows);
  return groups;
}

import { useCallback, useSyncExternalStore } from 'react';
import { runAction } from './actions';
import type { ThreadAssign } from './assignee-picker';
import { threadLabel, type Priority, type Thread } from './thread-card';

// A ticket's priority, labels and place on the board are saved here. Each change shows at once, on the card and in the
// open sheet, and is taken back with a message when the server refuses it. Writes go out one at a time, so quick
// changes to the same ticket reach the server in the order they were made.
export type TicketFields = Pick<Thread, 'priority' | 'labels' | 'position'>;

export const priorities: { value: Priority; name: string }[] = [
  { value: 'urgent', name: 'Urgent' },
  { value: 'high', name: 'High' },
  { value: 'medium', name: 'Medium' },
  { value: 'low', name: 'Low' },
];
export const priorityName = (value: Priority | undefined) => priorities.find((priority) => priority.value === value)?.name;
const priorityRank = (value: Priority | undefined) => {
  const rank = priorities.findIndex((priority) => priority.value === value);
  return rank < 0 ? priorities.length : rank;
};
export const comparePriority = (a: Priority | undefined, b: Priority | undefined) => priorityRank(a) - priorityRank(b);
// comparePosition puts the highest position first. A row without one was just created, so it goes on top.
export const comparePosition = (a: number | undefined, b: number | undefined) => a === b ? 0 : a === undefined ? -1 : b === undefined ? 1 : b - a;

export const maxLabels = 5;
export const maxLabelLength = 24;
export const sameLabel = (a: string, b: string) => a.toLowerCase() === b.toLowerCase();
// boardLabels lists every label used on the given tickets once, in alphabetical order.
export function boardLabels(threads: Thread[]) {
  const names = new Map<string, string>();
  for (const thread of threads) for (const label of thread.labels ?? []) if (!names.has(label.toLowerCase())) names.set(label.toLowerCase(), label);
  return [...names.values()].sort((a, b) => a.localeCompare(b));
}

// movable says whether the server keeps priority, labels and a shared order; older servers send no position.
export const movable = (thread: Pick<Thread, 'position'>) => thread.position !== undefined;

type Waiting = { id: string; fields: TicketFields };
let waiting: Waiting[] = [];
const listeners = new Set<() => void>();
function setWaiting(next: Waiting[]) {
  waiting = next;
  for (const listener of listeners) listener();
}
function subscribe(listener: () => void) {
  listeners.add(listener);
  return () => { listeners.delete(listener); };
}

// useTicketFields returns a function that lays the changes still being saved over a ticket.
export function useTicketFields() {
  const rows = useSyncExternalStore(subscribe, () => waiting);
  return useCallback((thread: Thread) => rows.reduce((shown, row) => row.id === thread.id ? { ...shown, ...row.fields } : shown, thread), [rows]);
}

const writeTimeoutMs = 15_000;
let last: Promise<unknown> = Promise.resolve();
// signedIn changes on sign-out. Changes still waiting their turn are then never sent, and one already on its way
// reports nothing.
let signedIn = 0;
const never = new Promise<never>(() => {});

// dropQueuedWrites forgets every change that was not sent yet, so none goes out after its person signs out.
export function dropQueuedWrites() {
  signedIn++;
  last = Promise.resolve();
  setWaiting([]);
}

function write(id: string, path: 'priority' | 'labels' | 'position', body: object, fields: TicketFields, what: string, assign: ThreadAssign) {
  const row: Waiting = { id, fields };
  setWaiting([...waiting, row]);
  const from = signedIn;
  const send = async () => {
    if (from !== signedIn) return never;
    // A server that never answers must not hold up the changes waiting behind this one.
    const timeout = new AbortController();
    const timer = window.setTimeout(() => timeout.abort(), writeTimeoutMs);
    try {
      let response: Response;
      let saved: TicketFields;
      try {
        response = await fetch(`/ui/api/v1/threads/${encodeURIComponent(id)}/${path}`, {
          method: 'PUT',
          headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': assign.csrf },
          credentials: 'same-origin',
          cache: 'no-store',
          body: JSON.stringify(body),
          signal: timeout.signal,
        });
        // An unset priority or empty label list is left out of the answer, so the field is read as cleared.
        saved = response.ok ? await response.json() as TicketFields : {};
      } catch {
        throw new Error(`${what} Check your connection, then try again.`);
      }
      if (!response.ok) throw new Error(`${what} Try again.`);
      if (from !== signedIn) return never;
      assign.saved?.(id, { [path]: saved[path] });
    } catch (error) {
      if (from !== signedIn) return never;
      // The board this change was made on may be out of date, so it is read again before the person tries once more.
      assign.refused?.();
      throw error;
    } finally {
      window.clearTimeout(timer);
      setWaiting(waiting.filter((other) => other !== row));
    }
  };
  const result = last.then(send, send);
  last = result.catch(() => undefined);
  return result;
}

export function savePriority(thread: Thread, priority: Priority | undefined, assign: ThreadAssign) {
  const save = (value: Priority | undefined) => write(thread.id, 'priority', { priority: value ?? null }, { priority: value }, 'The priority was not saved.', assign);
  return runAction({
    label: priority ? `Priority ${priorityName(priority)}: ${threadLabel(thread)}` : `Priority cleared: ${threadLabel(thread)}`,
    run: () => save(priority),
    undo: () => save(thread.priority),
    quiet: true,
  });
}

export function saveLabels(thread: Thread, labels: string[], assign: ThreadAssign) {
  const save = (value: string[]) => write(thread.id, 'labels', { labels: value }, { labels: value }, 'The labels were not saved.', assign);
  return runAction({
    label: labels.length ? `Labels: ${labels.join(', ')}` : 'Labels cleared',
    run: () => save(labels),
    undo: () => save(thread.labels ?? []),
    quiet: true,
  });
}

export type Place = { above?: Thread; below?: Thread };

// between is the place shown while a move is being saved; the server's own number replaces it.
function between({ above, below }: Place) {
  const high = above?.position;
  const low = below?.position;
  if (high !== undefined && low !== undefined) return (high + low) / 2;
  if (high !== undefined) return high - 1;
  return low === undefined ? undefined : low + 1;
}

// savePlace moves a ticket directly under above and over below. from is where it was, for undo.
export function savePlace(thread: Thread, to: Place, from: Place, words: string, assign: ThreadAssign) {
  const save = (place: Place) => write(thread.id, 'position', { above: place.above?.id ?? null, below: place.below?.id ?? null }, { position: between(place) }, 'The card was not moved.', assign);
  return runAction({
    label: words,
    run: () => save(to),
    undo: () => save(from),
    quiet: true,
  });
}

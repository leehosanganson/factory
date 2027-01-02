import type { RefObject } from 'react';
import { personWorking, requestStatus } from './status';
import type { Thread } from './thread-card';

import type { PageLink } from './thread-pages';

export type ThreadPage = PageLink & { threads?: Thread[] };
export type ThreadRead = { thread: Thread; order: number };
// Every read of a ticket takes the next number, so the later of two answers is known. savedFields are changes saved here
// that a read from before them must not undo.
export type ReadOrder = { threadReadOrder: RefObject<number>; savedFields: RefObject<SavedFields> };

export function newestThreadRead(previous: ThreadRead | undefined, incoming: ThreadRead) {
  if (!previous) return incoming;
  const done = requestStatus(incoming.thread).key === 'done';
  // Undo of a Keep opens a finished request again, which only a read that started later can know.
  if (done !== (requestStatus(previous.thread).key === 'done')) return done || incoming.order > previous.order ? incoming : previous;
  const a = incoming.thread.updated_at;
  const b = previous.thread.updated_at;
  // Date.parse drops the sub-millisecond part of the server's timestamps.
  const fraction = (timestamp: string) => (timestamp.match(/\.(\d+)/)?.[1] ?? '').padEnd(9, '0');
  const comparison = Date.parse(a) - Date.parse(b) || fraction(a).localeCompare(fraction(b)) || incoming.order - previous.order;
  return comparison >= 0 ? incoming : previous;
}

// 'history' means that every loaded page was read again: a row that is not there is gone, unless it changed locally during the read.
export function mergeThreadReads(previous: ThreadRead[], incoming: ThreadRead[], mode: 'reset' | 'older' | 'history', kept: (row: ThreadRead) => boolean) {
  const seen = new Map(previous.map((row) => [row.thread.id, row]));
  const page = new Map(incoming.map((row) => [row.thread.id, newestThreadRead(seen.get(row.thread.id), row)]));
  if (mode === 'older') return [...new Map([...seen, ...page]).values()];
  if (mode === 'reset') return [...page.values()];
  return [...page.values(), ...previous.filter((row) => !page.has(row.thread.id) && kept(row))];
}

// A partial write may come from an older server. Keep state across metadata-only
// edits, but never carry the old state over a changed input to requestStatus.
export function patchThread(thread: Thread, fields: Partial<Thread>): Thread {
  const changed = ['status', 'outcome', 'completed_at', 'queued', 'stopping'].some(key => key in fields);
  const resetStart = personWorking(thread) && (changed || ('owner' in fields && fields.owner !== thread.owner));
  // can_stop is left out when false, so a write that reports the status also settles it.
  return { ...thread, backlog: changed && thread.backlog ? false : thread.backlog, state: changed || resetStart ? undefined : thread.state, started_at: resetStart ? undefined : thread.started_at, can_stop: 'status' in fields ? undefined : thread.can_stop, ...fields };
}

// A saved assignee, priority, label list or place holds over every read that started before it was saved, so a slow
// refresh never puts the old value back. Each write keeps its own order: a later write must not renew an earlier one.
export type SavedFields = Map<string, { fields: Partial<Thread>; order: number }[]>;
export const savedAfter = (saved: SavedFields, id: string, order: number) => (saved.get(id)?.at(-1)?.order ?? 0) > order;
export function withSaved(saved: SavedFields, thread: Thread, order: number) {
  return (saved.get(thread.id) ?? []).reduce((row, write) => order < write.order ? patchThread(row, write.fields) : row, thread);
}

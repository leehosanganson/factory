import { Writes } from './optimistic';
import type { Entry } from './discussion-rows';
import type { TicketFields } from './ticket-fields';
import type { ApiError } from './api';

export type CommentWrite = {
  id: string;
  key: string;
  body: string;
  created: string;
  author: string;
  steerJob?: string;
  starting: boolean;
  noteCount?: number;
  owner?: string;
  reason?: string;
  saved?: Entry;
};

type Write = { id: string; fields: TicketFields } | CommentWrite;
export const ticketWrites = new Writes<Write>(undefined, row => row.id);

const prefix = 'factory.comment.v1:';
const unknownResult = 'No answer';
const week = 7 * 24 * 60 * 60 * 1000;

export function removeStoredComment(row: CommentWrite) {
  try { localStorage.removeItem(prefix + row.key); } catch { /* Storage is optional. */ }
}

export function forgetComment(row: CommentWrite) {
  removeStoredComment(row);
  ticketWrites.replace(row);
}

function stored(key: string): CommentWrite | undefined {
  const row = JSON.parse(localStorage.getItem(key) ?? 'null') as CommentWrite;
  if (!row || typeof row.key !== 'string' || key !== prefix + row.key || typeof row.body !== 'string' || typeof row.author !== 'string' ||
    typeof row.id !== 'string' || typeof row.created !== 'string' || (row.steerJob !== undefined && typeof row.steerJob !== 'string')) return;
  const created = Date.parse(row.created);
  if (!Number.isFinite(created) || Date.now() - created > week) {
    localStorage.removeItem(key);
    return;
  }
  return { id: row.id, key: row.key, author: row.author, body: row.body, created: row.created, steerJob: row.steerJob, starting: !!row.starting,
    noteCount: Number.isSafeInteger(row.noteCount) ? row.noteCount : 0, owner: typeof row.owner === 'string' ? row.owner : undefined,
    reason: typeof row.reason === 'string' ? row.reason : row.owner ? undefined : unknownResult };
}

export function clearComments(author?: string) {
  ticketWrites.reset();
  try {
    for (const key of Object.keys(localStorage)) {
      if (!key.startsWith(prefix)) continue;
      try { if (stored(key)?.author === author) localStorage.removeItem(key); } catch { /* Ignore a damaged record. */ }
    }
  } catch { /* Storage is optional. */ }
}

// Hold a browser lock for the lifetime of this attempt, including time in the ticket queue.
// Closing or reloading the tab releases it even if the POST never answered.
export function claimComment(row: CommentWrite, retry?: CommentWrite) {
  if (!row.author) return true;
  const key = prefix + row.key;
  try {
    if (retry && !stored(key)?.reason) return false;
    row.owner = crypto.randomUUID();
    if (navigator.locks) void navigator.locks.request(prefix + row.owner, () => new Promise<void>(resolve => {
      const check = () => {
        if (!ticketWrites.snapshot().includes(row)) { stop(); resolve(); }
      };
      const stop = ticketWrites.subscribe(check);
      check();
    }));
    localStorage.setItem(key, JSON.stringify(row));
  } catch { row.owner = undefined; }
  return true;
}

export function failedComment(row: CommentWrite, reason: string) {
  const failed = { ...row, owner: undefined, reason };
  if (row.owner) {
    const key = prefix + row.key;
    try {
      if (stored(key)?.owner !== row.owner) return;
      localStorage.setItem(key, JSON.stringify(failed));
    } catch { /* Keep it in this tab. */ }
  }
  return failed;
}

export function restoreWrites(author?: string) {
  if (!author) return;
  function sync(key: string, initial = false) {
    if (!key.startsWith(prefix)) return;
    try {
      const row = stored(key);
      if (initial && row?.author !== author) {
        localStorage.removeItem(key);
        return;
      }
      const old = ticketWrites.snapshot().find((item): item is CommentWrite => 'key' in item && prefix + item.key === key);
      if (!row || row.author !== author) {
        if (old && !old.saved) ticketWrites.replace(old);
        return;
      }
      if (old && old.owner === row.owner && old.reason === row.reason) return;
      if (old) ticketWrites.replace(old, row);
      else ticketWrites.add(row);
      if (!row.owner) return;
      const interrupted = () => {
        if (ticketWrites.snapshot().includes(row)) ticketWrites.replace(row, failedComment(row, unknownResult));
      };
      if (navigator.locks) void navigator.locks.request(prefix + row.owner, interrupted);
      else interrupted();
    } catch { /* Ignore one damaged record. */ }
  }
  function changed(event: StorageEvent) {
    if (event.key) sync(event.key);
  }
  window.addEventListener('storage', changed);
  try {
    for (const key of Object.keys(localStorage)) sync(key, true);
  } catch { /* Storage is optional. */ }
  return () => window.removeEventListener('storage', changed);
}

export function commentFailure(error: ApiError) {
  if (error.name === 'AbortError') return unknownResult;
  if (error.code === 'agent_unavailable') return 'No agent available';
  if (error.code === 'thread_closed') return 'Ticket closed';
  switch (error.status) {
    case 401: return 'Sign in again';
    case 403: return 'Not allowed';
    case 404: return 'Ticket unavailable';
    case 409: return 'Ticket changed';
    case 413: return 'Too long';
    case 429: return 'Too many comments';
    default: return !error.status ? 'No connection' : error.status >= 500 ? 'Server error' : 'Comment refused';
  }
}

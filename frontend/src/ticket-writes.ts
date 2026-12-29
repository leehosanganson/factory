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
  reason?: string;
  saved?: Entry;
};

export const ticketWrites = new Writes<{ id: string; fields: TicketFields } | CommentWrite>();

// One record per intent: a second tab sending a different comment cannot overwrite it.
const prefix = 'factory.comment.v1:';
const unknownResult = 'No answer';
export function keepComment(row: CommentWrite) {
  if (!row.author) return;
  try { localStorage.setItem(prefix + row.key, JSON.stringify(row)); } catch { /* Keep it in this tab. */ }
}

export function removeStoredComment(row: CommentWrite) {
  try { localStorage.removeItem(prefix + row.key); } catch { /* Storage is optional. */ }
}

export function forgetComment(row: CommentWrite) {
  removeStoredComment(row);
  ticketWrites.replace(row);
}

// A reload may interrupt a POST after the server saved it. Never send again automatically.
export function restoreWrites(author?: string) {
  const rows: CommentWrite[] = [];
  if (author) {
    try {
      for (const key of Object.keys(localStorage)) {
        if (!key.startsWith(prefix)) continue;
        try {
          const row = JSON.parse(localStorage.getItem(key)!) as CommentWrite;
          if (row?.author !== author || typeof row.key !== 'string' || key !== prefix + row.key || typeof row.body !== 'string' ||
            typeof row.id !== 'string' || typeof row.created !== 'string' || (row.steerJob !== undefined && typeof row.steerJob !== 'string')) continue;
          rows.push({ id: row.id, key: row.key, author, body: row.body, created: row.created, steerJob: row.steerJob, starting: !!row.starting,
            reason: typeof row.reason === 'string' ? row.reason : unknownResult });
        } catch { /* Ignore one damaged record. */ }
      }
    } catch { /* Storage is optional. */ }
  }
  ticketWrites.reset(rows.sort((a, b) => a.created.localeCompare(b.created)));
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

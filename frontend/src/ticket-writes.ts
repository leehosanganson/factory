import { Writes } from './optimistic';
import type { Entry } from './discussion-rows';
import type { TicketFields } from './ticket-fields';
import type { ApiError } from './api';

export type CommentDraft = {
  body: string;
  steerJob?: string;
  replyOnly?: boolean;
  starting: boolean;
  noteCount?: number;
};

export type CommentWrite = CommentDraft & {
  id: string;
  key: string;
  sequence: number;
  author: string;
  reason?: string;
  saved?: Entry;
};

type Write = { id: string; fields: TicketFields } | CommentWrite;
export const ticketWrites = new Writes<Write>(undefined, row => row.id);

const prefix = 'factory.comment.v1:';
const unknownResult = 'No answer';
let sequence = 0;
export const nextSequence = () => ++sequence;

export function storeComment(row: CommentWrite) {
  if (!row.author) return;
  try { sessionStorage.setItem(prefix + row.key, JSON.stringify(row)); } catch { /* Keep the in-memory row. */ }
}

export function removeStoredComment(row: CommentWrite) {
  try { sessionStorage.removeItem(prefix + row.key); } catch { /* Storage is optional. */ }
}

export function forgetComment(row: CommentWrite) {
  removeStoredComment(row);
  ticketWrites.replace(row);
}

export function clearComments() {
  ticketWrites.reset();
  try {
    for (const key of Object.keys(sessionStorage)) if (key.startsWith(prefix)) sessionStorage.removeItem(key);
  } catch { /* Storage is optional. */ }
}

export function restoreWrites(author?: string) {
  if (!author) return clearComments();
  const rows: CommentWrite[] = [];
  try {
    for (const key of Object.keys(sessionStorage)) {
      if (!key.startsWith(prefix)) continue;
      try {
        const row = JSON.parse(sessionStorage.getItem(key) ?? 'null') as CommentWrite;
        if (!row || row.author !== author || typeof row.key !== 'string' || key !== prefix + row.key || typeof row.body !== 'string' ||
          typeof row.id !== 'string' || !Number.isSafeInteger(row.sequence) ||
          (row.replyOnly !== undefined && typeof row.replyOnly !== 'boolean') ||
          (row.steerJob !== undefined && typeof row.steerJob !== 'string')) {
          sessionStorage.removeItem(key);
          continue;
        }
        sequence = Math.max(sequence, row.sequence);
        rows.push({ id: row.id, key: row.key, author, body: row.body, sequence: row.sequence, steerJob: row.steerJob,
          starting: !!row.starting, replyOnly: row.replyOnly, noteCount: Number.isSafeInteger(row.noteCount) ? row.noteCount : 0,
          reason: typeof row.reason === 'string' && row.reason || unknownResult });
      } catch { /* Ignore one damaged record. */ }
    }
  } catch { /* Storage is optional. */ }
  ticketWrites.reset(rows.sort((a, b) => a.sequence - b.sequence));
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

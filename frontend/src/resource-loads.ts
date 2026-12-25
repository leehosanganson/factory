import { useEffect, useState } from 'react';
import { api } from './api';
import { notebookCall } from './notebook-api';
import type { Thread } from './thread-card';
import type { ThreadPage } from './thread-reads';

const requestPageSize = 100;
// A notebook call that does not answer in time counts as unreadable, so it cannot hold up the rest.
const loadTimeoutMs = 15000;
// Notebook calls share a small queue on the Worker with everyone else, so only three run at once.
export const notebookLoadsAtOnce = 3;

// notebookLoad sends one read of a notebook. It is stopped when the page is left, and after the time limit, so a call that
// never answers does not stay open and hold a place in the Worker's queue.
export function notebookLoad<T>(path: string, page: AbortSignal): Promise<T> {
  const call = new AbortController();
  const stop = () => call.abort();
  page.addEventListener('abort', stop, { once: true });
  const timer = window.setTimeout(stop, loadTimeoutMs);
  return notebookCall<T>(path, 'GET', '', undefined, undefined, call.signal)
    .finally(() => { window.clearTimeout(timer); page.removeEventListener('abort', stop); });
}

function mergeThreads(previous: Thread[], incoming: Thread[]) {
  const byID = new Map(previous.map((thread) => [thread.id, thread]));
  for (const thread of incoming) byID.set(thread.id, thread);
  return [...byID.values()];
}

const incompleteRequests = 'Factory could not read every request.';
export const requestsFailure = 'Requests could not be loaded.';

// readRequests reads one listing of requests page by page, the way the board does. A submitter's own requests are
// paged by cursor; an operator's by sequence. scope=project is the submitter's listing of shared projects.
async function readRequests(submitter: boolean, scope: string, signal: AbortSignal, add: (rows: Thread[]) => void) {
  let cursor = '';
  let before: number | undefined;
  let snapshot: number | undefined;
  for (;;) {
    const query = new URLSearchParams({ limit: String(requestPageSize) });
    if (scope) query.set('scope', scope);
    if (submitter && cursor) query.set('cursor', cursor);
    if (!submitter && before !== undefined) {
      query.set('before_sequence', String(before));
      query.set('snapshot_sequence', String(snapshot));
    }
    const page = await api<ThreadPage>(`/v1/threads?${query}`, { signal });
    add(page.threads ?? []);
    if (!page.has_more) return;
    if (submitter) {
      cursor = page.next_cursor ?? '';
      if (!cursor) throw new Error(incompleteRequests);
    } else {
      if (page.next_sequence === undefined || page.snapshot_sequence === undefined) throw new Error(incompleteRequests);
      before = page.next_sequence;
      snapshot = page.snapshot_sequence;
    }
  }
}

type RequestLoad = { threads: Thread[]; state: 'loading' | 'done' | 'partial' | 'failed'; pending: boolean; retry: () => void };

export function useRequests(role: string | undefined, version?: number): RequestLoad {
  const [pending, setPending] = useState(false);
  const [threads, setThreads] = useState<Thread[]>([]);
  const [state, setState] = useState<RequestLoad['state']>('loading');
  const [attempt, setAttempt] = useState(0);
  useEffect(() => {
    if (role === undefined) return;
    const controller = new AbortController();
    const submitter = role === 'submitter';
    const scopes = submitter ? ['', 'project'] : [''];
    let incoming: Thread[] = [];
    // The project page replaces a snapshot only once all pages have arrived. Everything streams rows.
    if (version === undefined) { setThreads([]); setState('loading'); }
    const add = (rows: Thread[]) => {
      if (controller.signal.aborted) return;
      incoming = mergeThreads(incoming, rows);
      if (version === undefined) setThreads(incoming);
    };
    (async () => {
      try {
        for (const scope of scopes) await readRequests(submitter, scope, controller.signal, add);
        if (controller.signal.aborted) return;
        setThreads(incoming);
        setState('done');
      } catch {
        if (controller.signal.aborted) return;
        setThreads(previous => previous.length ? previous : incoming);
        setState(previous => previous === 'done' ? previous : incoming.length || previous === 'partial' ? 'partial' : 'failed');
      } finally {
        if (!controller.signal.aborted) setPending(false);
      }
    })();
    return () => controller.abort();
  }, [role, attempt, version]);
  return { threads, state, pending, retry: () => { setPending(true); setAttempt(value => value + 1); } };
}

import { useCallback, useEffect, useRef, useState } from 'react';
import { api, type ApiError } from './api';
import { follow, ticketNews } from './asset-news';
import { notebookCall } from './notebook-api';
import { readOnNews, readSignal } from './read-on-news';
import type { Thread } from './thread-card';
import { newestThreadRead, type ThreadPage } from './thread-reads';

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

const incompleteRequests = 'Factory could not read every ticket.';
export const requestsFailure = 'Tickets could not be loaded.';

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
    const page = await api<ThreadPage>(`/v1/threads?${query}`, { signal: readSignal(signal) });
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

// putSingle puts one ticket that was read on its own into the list, unless the list has a newer one.
function putSingle(threads: Thread[], id: string, thread?: Thread) {
  const at = threads.findIndex(row => row.id === id);
  if (!thread) return at < 0 ? threads : threads.filter(row => row.id !== id);
  if (at < 0) return [...threads, thread];
  const newest = newestThreadRead({ thread: threads[at], order: 0 }, { thread, order: 1 }).thread;
  return threads.map((row, index) => index === at ? newest : row);
}

type RequestLoad = { threads: Thread[]; state: 'loading' | 'done' | 'partial' | 'failed'; pending: boolean; retry: () => void };

// Assets follows individual tickets. Projects refresh the whole list together with the canvas links.
export function useRequests(role: string | undefined, version?: number, live = false): RequestLoad {
  const [pending, setPending] = useState(false);
  const [threads, setThreads] = useState<Thread[]>([]);
  const [state, setState] = useState<RequestLoad['state']>('loading');
  const [attempt, setAttempt] = useState(0);
  // quiet is set for a read that nobody asked for, which must not empty the list. order tells an older answer from a newer one.
  const quiet = useRef(false);
  const order = useRef(0);
  // One listing runs at a time. again is set when it has to be followed by one more.
  const busy = useRef(false);
  const again = useRef(false);
  // singles are the tickets that were read on their own, without a thread when the person may no longer open it.
  const singles = useRef(new Map<string, { thread?: Thread; order: number }>());
  const refresh = useCallback(() => { quiet.current = true; setAttempt(value => value + 1); }, []);
  useEffect(() => {
    if (role === undefined) return;
    const submitter = role === 'submitter';
    const scopes = submitter ? ['', 'project'] : [''];
    const load = async (page: AbortSignal) => {
      let incoming: Thread[] = [];
      const started = ++order.current;
      const streams = version === undefined && !quiet.current;
      quiet.current = again.current = false;
      busy.current = true;
      // The project page replaces a snapshot only once all pages have arrived. Everything streams rows.
      if (streams) { setThreads([]); setState('loading'); }
      // A ticket that was read on its own after this listing began is newer than its row here.
      const settle = () => {
        for (const [id, single] of singles.current) if (single.order > started) incoming = putSingle(incoming, id, single.thread);
        return incoming;
      };
      const add = (rows: Thread[]) => {
        if (page.aborted) return;
        incoming = mergeThreads(incoming, rows);
        if (streams) setThreads(settle());
      };
      try {
        for (const scope of scopes) await readRequests(submitter, scope, page, add);
        if (page.aborted) return;
        setThreads(settle());
        singles.current.clear();
        setState('done');
      } catch {
        if (page.aborted) return;
        settle();
        setThreads(previous => previous.length ? previous : incoming);
        setState(previous => previous === 'done' ? previous : incoming.length || previous === 'partial' ? 'partial' : 'failed');
      } finally {
        if (!page.aborted) {
          setPending(false);
          busy.current = false;
          if (again.current) refresh();
        }
      }
    };
    if (version !== undefined) return readOnNews(load, () => true).stop;
    const controller = new AbortController();
    void load(controller.signal);
    return () => controller.abort();
  }, [role, attempt, version, refresh]);
  useEffect(() => {
    if (!live || role === undefined || version !== undefined) return;
    const page = new AbortController();
    const { signal } = page;
    const stop = follow(ticketNews, async ids => {
      if (!ids) {
        if (busy.current) again.current = true;
        else refresh();
        return;
      }
      for (const id of ids) {
        const started = ++order.current;
        let thread: Thread | undefined;
        try {
          thread = (await api<{ thread: Thread }>('/v1/threads/' + encodeURIComponent(id), { signal: readSignal(signal) })).thread;
        } catch (error) {
          if (signal.aborted) return;
          if ((error as ApiError).status !== 404) continue;
        }
        singles.current.set(id, { thread, order: started });
        setThreads(previous => putSingle(previous, id, thread));
      }
    });
    return () => { stop(); page.abort(); };
  }, [role, live, version, refresh]);
  return { threads, state, pending, retry: () => { setPending(true); setAttempt(value => value + 1); } };
}

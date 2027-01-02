import { useCallback, useMemo, useRef, useState } from 'react';
import { api, type ApiError } from './api';
import { mergeThreadReads, savedAfter, withSaved, type ThreadPage, type ThreadRead, type ReadOrder } from './thread-reads';
import { readPages, type ThreadPagination, type ThreadReadMode } from './thread-pages';
import type { SignedIn } from './use-session';

export const threadListTimeoutMs = 10_000;

// useOwnTickets reads the signed-in person's tickets page by page; for an admin that is every ticket.
export function useOwnTickets({ session, mounted }: SignedIn, { threadReadOrder, savedFields }: ReadOrder) {
  const [threadReads, setThreadReads] = useState<ThreadRead[]>([]);
  const threads = useMemo(() => threadReads.map((row) => row.thread), [threadReads]);
  const [threadPagination, setThreadPagination] = useState<ThreadPagination>({ page: {} });
  const threadPaginationRef = useRef(threadPagination);
  const threadListRead = useRef<{ mode: ThreadReadMode; controller: AbortController } | null>(null);
  const [threadLoading, setThreadLoading] = useState('');
  const [threadPageError, setThreadPageError] = useState('');

  // refreshThreads, loadProjectThreads and inspectThread (use-open-ticket.ts) answer true when what they read is on the page.
  const refreshThreads = useCallback(async (mode: ThreadReadMode = 'reset'): Promise<boolean> => {
    const owner = session.role === 'submitter';
    const pagination = threadPaginationRef.current;
    const older = mode === 'older';
    const quiet = mode === 'quiet';
    const previous = threadListRead.current;
    if (!mounted.current || (previous && mode !== 'reset' && !(older && previous.mode === 'quiet'))) return false;
    const pageAfter = (page?: ThreadPage) => {
      const query = new URLSearchParams({ limit: '50' });
      if (page && owner) query.set('cursor', page.next_cursor ?? '');
      else if (page) {
        query.set('before_sequence', String(page.next_sequence));
        query.set('snapshot_sequence', String(page.snapshot_sequence));
      }
      return query;
    };
    if (older && (!pagination.page.has_more || pagination.expired || owner && !pagination.page.next_cursor)) return false;
    const controller = new AbortController();
    const read = { mode, controller };
    threadListRead.current = read;
    previous?.controller.abort();
    let timeout: number | undefined;
    const order = ++threadReadOrder.current;
    const current = () => threadListRead.current === read && mounted.current;
    if (!quiet) {
      setThreadLoading(older ? 'Loading older tickets…' : 'Refreshing…');
      setThreadPageError('');
    }
    function updatePagination(next: ThreadPagination) {
      threadPaginationRef.current = next;
      setThreadPagination(next);
    }
    try {
      const { threads, pagination: nextPage } = await readPages(pagination, mode, async (after) => {
        window.clearTimeout(timeout);
        timeout = window.setTimeout(() => controller.abort(), threadListTimeoutMs);
        const next = await api<ThreadPage>(`/v1/threads?${pageAfter(after)}`, { signal: controller.signal }, session.csrf);
        controller.signal.throwIfAborted();
        return next;
      }, !owner);
      if (!current()) return false;
      const incoming = threads.map((thread) => ({ thread: withSaved(savedFields.current, thread, order), order }));
      setThreadReads((rows) => mergeThreadReads(rows, incoming, quiet && pagination.depth ? 'history' : older ? 'older' : 'reset',
        // Added or moved here while the pages were read, so it may have slipped between two of them.
        (row) => row.order > order || savedAfter(savedFields.current, row.thread.id, order)));
      setThreadPageError('');
      updatePagination(nextPage);
      return true;
    } catch (error) {
      if (!current() || quiet) return false;
      if (!controller.signal.aborted && owner && older && (error as ApiError).code === 'invalid_request') {
        updatePagination({ ...pagination, expired: true });
      } else {
        const message = controller.signal.aborted ? 'Loading tickets timed out. Try again.' : (error as Error).message;
        setThreadPageError(message);
      }
    } finally {
      window.clearTimeout(timeout);
      if (current()) {
        threadListRead.current = null;
        if (!quiet) setThreadLoading('');
      }
    }
    return false;
  }, [session.csrf, session.role, mounted, threadReadOrder, savedFields]);

  function stop() {
    const read = threadListRead.current;
    threadListRead.current = null;
    read?.controller.abort();
  }
  function reset() {
    setThreadReads([]);
    threadPaginationRef.current = { page: {} };
    setThreadPagination(threadPaginationRef.current);
    setThreadLoading('');
    setThreadPageError('');
  }
  return { threads, setThreadReads, threadPagination, threadPaginationRef, threadLoading, threadPageError, threadListRead, refreshThreads, stop, reset };
}

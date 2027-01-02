import { useRef, useState } from 'react';
import type { Thread } from './thread-card';
import { api } from './api';
import { savedAfter, withSaved, type ThreadPage, type ReadOrder } from './thread-reads';
import { readPages, type ThreadPagination } from './thread-pages';
import type { SignedIn } from './use-session';
import { threadListTimeoutMs } from './use-own-tickets';

// useProjectTickets reads the Everyone list of a submitter.
export function useProjectTickets({ session, mounted }: SignedIn, { threadReadOrder, savedFields }: ReadOrder) {
  const [projectThreads, setProjectThreads] = useState<Thread[]>([]);
  const [projectHasMore, setProjectHasMore] = useState(false);
  const [projectStatus, setProjectStatus] = useState('');
  const [projectError, setProjectError] = useState('');
  const projectRead = useRef(0);
  const projectPagination = useRef<ThreadPagination>({ page: {} });
  // projectBusy is true while a read that shows its status runs. A quiet read asked for meanwhile is owed until it ends.
  const projectBusy = useRef(false);
  const projectOwed = useRef(false);

  // loadProjectThreads reads every request others may see in the projects this submitter may read.
  // quiet reads every page already loaded again after a change by someone else, and shows no status.
  async function loadProjectThreads(older = false, quiet = false): Promise<boolean> {
    if (quiet && projectBusy.current) { projectOwed.current = true; return false; }
    const read = ++projectRead.current;
    if (!quiet) {
      projectBusy.current = true;
      setProjectError('');
      setProjectStatus(older ? 'Loading older tickets…' : 'Loading tickets…');
    }
    const order = ++threadReadOrder.current;
    try {
      const mode = older ? 'older' : quiet ? 'quiet' : 'reset';
      const { threads: incoming, pagination } = await readPages(projectPagination.current, mode, async (after) => {
        const cursor = after?.next_cursor ? `&cursor=${encodeURIComponent(after.next_cursor)}` : '';
        const next = await api<ThreadPage>(`/v1/threads?scope=project${cursor}`, { signal: quiet ? AbortSignal.timeout(threadListTimeoutMs) : undefined }, session.csrf);
        if (read !== projectRead.current) throw new Error('A newer read took over.');
        return next;
      });
      if (!mounted.current) return false;
      setProjectError('');
      // A ticket that moved between two pages can be in both; the later read counts.
      const fresh = new Map(incoming.map((row) => [row.id, withSaved(savedFields.current, row, order)]));
      setProjectThreads((rows) => {
        if (older) return [...new Map([...rows, ...fresh.values()].map(row => [row.id, row])).values()];
        const kept = rows.filter((row) => quiet && !fresh.has(row.id) && savedAfter(savedFields.current, row.id, order));
        return [...fresh.values(), ...kept];
      });
      projectPagination.current = pagination;
      setProjectHasMore(!!pagination.page.has_more);
      projectBusy.current = false;
      setProjectStatus('');
      return true;
    } catch (error) {
      if (read === projectRead.current && !quiet) { projectBusy.current = false; setProjectStatus(''); setProjectError((error as Error).message); }
    }
    return false;
  }

  // drop makes a read that is on its way count for nothing.
  function drop() {
    projectRead.current++;
    projectBusy.current = false;
    setProjectStatus('');
  }
  function reset() {
    drop();
    projectPagination.current = { page: {} };
    projectOwed.current = false;
    setProjectThreads([]);
    setProjectError('');
  }
  return { projectThreads, setProjectThreads, projectHasMore, projectStatus, projectError, projectPagination, projectOwed, loadProjectThreads, drop, reset };
}

import { useEffect, useLayoutEffect, useRef } from 'react';
import type { Thread } from './thread-card';
import { useThreadEvents } from './thread-events';
import { projectsOf, type SignedIn } from './use-session';
import type { Inbox } from './use-inbox';
import type { Runs } from './use-runs';
import type { Schedules } from './use-schedules';
import type { TicketLists } from './use-ticket-lists';
import type { OpenTicket } from './use-open-ticket';

export type LiveTickets = ReturnType<typeof useLiveTickets>;

// useLiveTickets keeps what is on the page up to date: with the server's ticket events, with a timer, and after a change made
// here. It reads the lists and the open ticket again, and holds nothing itself.
export function useLiveTickets({ session, checkSession }: SignedIn, lists: TicketLists, ticket: OpenTicket, inbox: Inbox, { refreshJobs }: Runs, { refreshSchedules }: Schedules) {
  const { own, project, boardScope, historyOpen, historyFailed, readLists } = lists;
  const { refreshThreads } = own;
  const { projectStatus, projectOwed, projectPagination, loadProjectThreads } = project;
  const { thread, activeThreadID, threadMutationGeneration, inspectThread } = ticket;
  const { refreshInbox } = inbox;
  const { live: threadsLive, refresh: readBoardAgain } = useThreadEvents(session.authenticated && !session.must_change_password, refreshFromEvents);
  useEffect(() => {
    if (!session.authenticated || session.must_change_password) return;
    if (session.role === 'operator') { void refreshJobs(); void refreshSchedules(); }
    void refreshThreads();
    void refreshInbox();
    window.addEventListener('focus', checkSession);
    let ticks = 0;
    const timer = window.setInterval(async () => {
      // While the server sends ticket events, the timed read of the list is only a slow safety net.
      const listDue = ++ticks % 6 === 0 || !threadsLive.current || historyFailed.current;
      if (await checkSession() === 'changed') return;
      if (session.role === 'operator') { void refreshJobs(); void refreshSchedules(); }
      if (listDue) readLists();
      void refreshInbox();
      if (activeThreadID.current) void inspectThread(activeThreadID.current, undefined, true);
    }, 5000);
    return () => {
      inbox.stop();
      own.stop();
      window.removeEventListener('focus', checkSession);
      window.clearInterval(timer);
    };
    // inspectThread is a new function each render; depending on it would restart the session timers every render.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [session.authenticated, session.role, session.csrf, session.must_change_password, refreshJobs, refreshSchedules, refreshThreads, checkSession, refreshInbox]);

  // readBoard shows a change made here. Loaded history waits for its turn.
  function readBoard() {
    if (historyOpen()) return readBoardAgain();
    void refreshThreads('quiet');
    if (boardScope === 'project') void loadProjectThreads(false, true);
  }

  // refreshFromEvents reads what a ticket event says changed. It answers false while the lists cannot be read yet, so
  // the event is not lost.
  function refreshFromEvents(ids?: string[]) {
    if (!readLists()) return false;
    if (activeThreadID.current && (!ids || ids.includes(activeThreadID.current))) void inspectThread(activeThreadID.current, undefined, true);
    return true;
  }

  useEffect(() => {
    if (projectStatus || !projectOwed.current) return;
    projectOwed.current = false;
    if (boardScope === 'project') readBoardAgain();
    // Only the end of a read that showed its status pays the owed one.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [projectStatus]);
  // Drop closed projects before paint, even if the new ticket lists never arrive.
  const openProjects = useRef({ csrf: session.csrf, projects: projectsOf(session) });
  useLayoutEffect(() => {
    const last = openProjects.current;
    const projects = projectsOf(session);
    openProjects.current = { csrf: session.csrf, projects };
    if (session.role !== 'submitter' || last.csrf !== session.csrf || last.projects === projects) return;
    const allowed = new Set(session.repositories);
    const visible = (row: Thread) => !row.project || allowed.has(row.project);
    lists.dropClosed(visible);
    ticket.dropClosed(visible);
    // Only a change of the projects counts, not a new board or an opened request.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [session]);

  // True means the immediate reads succeeded. With older tickets loaded, only the open ticket
  // is read immediately. The board refresh is scheduled separately and can still fail.
  async function ticketChanged(id: string) {
    const reads: Promise<boolean>[] = [];
    if (activeThreadID.current === id) { threadMutationGeneration.current++; reads.push(inspectThread(id)); }
    if (historyOpen()) readBoardAgain();
    else {
      reads.push(refreshThreads('quiet'));
      if (boardScope === 'project') reads.push(loadProjectThreads(false));
    }
    return (await Promise.all(reads)).every(Boolean);
  }

  // refreshBoard is a press on Refresh.
  async function refreshBoard() {
    const reads = [refreshThreads()];
    // With older pages loaded, Refresh starts again from the newest one.
    if (boardScope === 'project') reads.push(loadProjectThreads(false, !projectPagination.current.depth));
    if (thread && activeThreadID.current === thread.id) reads.push(inspectThread(thread.id));
    return (await Promise.all(reads)).every(Boolean);
  }
  return { readBoard, readBoardAgain, ticketChanged, refreshBoard };
}

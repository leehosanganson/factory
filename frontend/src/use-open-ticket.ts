import { dockedReview } from './layout';
import { useEffect, useRef, useState } from 'react';
import { leaveToast } from './actions';
import { applyCriterion, type CriterionChange, type Criterion } from './ticket-criteria';
import type { TicketAsset } from './ticket-assets';
import type { CardAction, Thread } from './thread-card';
import { focusCardAction, type Job } from './request-review';
import type { GoalRef } from './goals';
import { api, type ApiError } from './api';
import { routeFromHash } from './route';
import { newestThreadRead, withSaved } from './thread-reads';
import type { SignedIn } from './use-session';
import type { Address } from './use-address';
import type { Notices } from './use-notices';
import type { TicketLists } from './use-ticket-lists';

export type OpenTicket = ReturnType<typeof useOpenTicket>;

// useOpenTicket holds the ticket that is open, on the Board or on its own page, and reads it. The effects that open and
// close it are in useFollowTicket.
export function useOpenTicket({ session, mounted }: SignedIn, { requestID, fullPage, route, markShown }: Address, { own: { setThreadReads }, order: { threadReadOrder, savedFields } }: TicketLists, setNotice: Notices['setNotice']) {
  const [unavailable, setUnavailable] = useState('');
  const [threadGoal, setThreadGoal] = useState<GoalRef | null>(null);
  const [thread, setThread] = useState<Thread | null>(null);
  // threadReadOnly is true while the open request is someone else's: its detail carries no controls.
  const [threadReadOnly, setThreadReadOnly] = useState(false);
  const threadDetailForeground = useRef(0);
  const threadDetailApplied = useRef(0);
  const [threadJobs, setThreadJobs] = useState<Job[]>([]);
  const [threadPending, setThreadPending] = useState(false);
  const threadMutationGeneration = useRef(0);
  const activeThreadID = useRef('');
  const threadHeading = useRef<HTMLHeadingElement>(null);
  const boardScroll = useRef<number | null>(null);
  const cardAction = useRef<{ id: string; action: CardAction } | null>(null);
  const threadSelection = useRef<{ id: string; action?: CardAction } | null>(null);
  const [threadFocus, setThreadFocus] = useState<typeof threadSelection.current>(null);

  async function inspectThread(id: string, selection?: { id: string }, quiet = false): Promise<boolean> {
    const generation = threadMutationGeneration.current;
    const order = ++threadReadOrder.current;
    if (!quiet) threadDetailForeground.current = order;
    // A poll only supersedes a pending selection once it supplies usable detail.
    const current = () => generation === threadMutationGeneration.current && activeThreadID.current === id && mounted.current
      && order >= threadDetailForeground.current && order >= threadDetailApplied.current;
    try {
      const result = await api<{ thread: Thread; criteria?: Criterion[]; assets?: TicketAsset[]; jobs?: Job[]; read_only?: boolean; goal?: GoalRef | null }>(`/v1/threads/${encodeURIComponent(id)}`, {}, session.csrf);
      if (!current()) return false;
      if (result.thread.id !== id) throw new Error('Ticket details did not match the requested ticket.');
      threadDetailApplied.current = order;
      // Older detail responses only carry some of the fallback fields on the last run.
      const last = result.jobs?.at(-1);
      const read = withSaved(savedFields.current, {
        outcome: last?.status === 'failed' ? 'failed' : last?.status === 'canceled' ? 'stopped' : undefined,
        stopping: last?.stopping, queued: last?.status === 'queued', ...result.thread, criteria: result.criteria ?? [], assets: result.assets ?? [],
      }, order);
      setUnavailable('');
      setThread(read);
      setThreadGoal(result.goal ?? null);
      setThreadReadOnly(result.read_only === true);
      setThreadJobs(result.jobs || []);
      const incoming = { thread: read, order };
      setThreadReads((rows) => rows.map((row) => row.thread.id === id ? newestThreadRead(row, incoming) : row));
      const pending = threadSelection.current;
      if (pending?.id === id) setThreadFocus(pending);
      return true;
    } catch (error) {
      if (current() && [403, 404].includes((error as ApiError).status ?? 0)) {
        setUnavailable(id);
        setThread(null);
        return false;
      }
      if (quiet) return false;
      if (mounted.current && selection && threadSelection.current === selection && (current() || session.role === 'operator')) threadSelection.current = null;
      if (current()) {
        if (selection && thread?.id !== id) setUnavailable(id);
        else setNotice((error as Error).message);
      }
    }
    return false;
  }

  // detailChanged reads the open ticket again. The server alone knows the order, the limit and what this person may
  // still open. A read that started before the change cannot replace this one.
  // It answers true when the new list is shown.
  async function detailChanged(id: string, change?: CriterionChange) {
    if (activeThreadID.current !== id) return false;
    // Even if this read fails, a late poll must not replace the write.
    threadDetailForeground.current = threadReadOrder.current + 1;
    if (change) setThread(current => current?.id === id ? { ...current, criteria: applyCriterion(current.criteria ?? [], change) } : current);
    return inspectThread(id, undefined, true);
  }

  function selectThread(id: string, action?: CardAction) {
    cardAction.current = action ? { id, action } : null;
    const target = '#request/' + encodeURIComponent(id);
    if (window.location.hash === target) {
      openThread(id);
      return;
    }
    if (routeFromHash(window.location.hash) !== 'workbench') {
      window.location.hash = target;
      return;
    }
    // Replace rather than stack peeks. Only our own board entries are safe to go back to.
    if (window.location.hash.startsWith('#request/')) history.replaceState(history.state, '', target);
    else {
      if (!window.location.hash) history.replaceState(null, '', '#workbench');
      boardScroll.current = window.scrollY;
      history.pushState({ fromBoard: true }, '', target);
    }
    markShown(target);
  }
  function closePeek() {
    if (history.state?.fromBoard) history.back();
    else window.location.replace('#workbench');
  }
  function openThread(id: string) {
    setUnavailable('');
    leaveToast(`thread:${id}`);
    const selection = { id, action: cardAction.current?.id === id ? cardAction.current.action : undefined };
    cardAction.current = null;
    threadSelection.current = selection;
    if (activeThreadID.current !== id) {
      activeThreadID.current = id;
      threadMutationGeneration.current++;
      setThread(null);
      setThreadJobs([]);
      setThreadPending(false);
    }
    void inspectThread(id, selection);
  }

  // followAddress opens the ticket the address names, or closes the one it no longer names.
  function followAddress() {
    const previous = activeThreadID.current;
    if (requestID) {
      if (fullPage) {
        boardScroll.current = null;
        window.scrollTo(0, 0);
      }
      if (previous !== requestID) openThread(requestID);
      else threadHeading.current?.focus({ preventScroll: true });
    } else if (previous) {
      activeThreadID.current = '';
      threadMutationGeneration.current++;
      threadSelection.current = null;
      setThreadFocus(null);
      setThread(null);
      setThreadJobs([]);
      if (route === 'workbench' && boardScroll.current !== null) window.scrollTo(0, boardScroll.current);
      boardScroll.current = null;
    }
  }
  const renderedThreadID = thread?.id;
  // focusOpened moves the focus to a ticket that was just opened, once it is on the page.
  function focusOpened() {
    const heading = threadHeading.current;
    if (!heading || !mounted.current || !threadFocus || threadFocus !== threadSelection.current || renderedThreadID !== threadFocus.id) return;
    threadSelection.current = null;
    heading.focus({ preventScroll: true });
    heading.closest('.request-peek')?.scrollTo(0, 0);
    if (threadFocus.action) focusCardAction(heading, threadFocus.action);
    // Narrowing the board can move the selected lane to a second row.
    if (window.matchMedia(dockedReview).matches) {
      document.querySelector('.ticket.is-selected')?.scrollIntoView({ block: 'nearest' });
    }
  }

  // dropClosed takes the ticket away when its project closed.
  function dropClosed(visible: (row: Thread) => boolean) {
    if (thread && !visible(thread)) {
      setUnavailable(thread.id);
      setThread(null);
    }
  }
  function reset() {
    activeThreadID.current = '';
    threadMutationGeneration.current++;
    threadSelection.current = null;
    setThreadPending(false);
    setThread(null);
    setThreadJobs([]);
  }
  return {
    thread, setThread, threadJobs, threadGoal, setThreadGoal, threadReadOnly, unavailable, threadHeading, threadFocus,
    threadPending, setThreadPending, activeThreadID, threadMutationGeneration,
    inspectThread, detailChanged, selectThread, closePeek, followAddress, focusOpened, dropClosed, reset,
  };
}

// useFollowTicket opens and closes the ticket after the address. It is called after the lists are read, because a ticket
// that is open when the person signs in is read after them.
export function useFollowTicket({ session }: SignedIn, { requestID, fullPage, route }: Address, { thread, threadFocus, followAddress, focusOpened }: OpenTicket) {
  useEffect(() => {
    if (!session.authenticated || session.must_change_password) return;
    followAddress();
    // followAddress is a new function each render; only a route or session change should open or close a request.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [requestID, fullPage, session.authenticated, session.must_change_password, route]);
  const renderedThreadID = thread?.id;
  useEffect(() => {
    focusOpened();
    // focusOpened is a new function each render, like followAddress.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [threadFocus, renderedThreadID, route]);
}

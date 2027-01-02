import { useLayoutEffect, useRef, useState } from 'react';
import { notify } from './actions';
import type { Thread } from './thread-card';
import { personWorking, requestStatus } from './status';
import { shownAssignment, type OwnerFields, type Person } from './thread-owner';
import { boardLabels } from './ticket-fields';
import { checkRequestTask, type Job } from './request-review';
import { api, idempotency, type ApiError } from './api';
import { patchThread } from './thread-reads';
import type { SignedIn } from './use-session';
import type { TicketLists } from './use-ticket-lists';
import type { OpenTicket } from './use-open-ticket';
import type { LiveTickets } from './use-live-tickets';

// postFollowup adds a follow-up Job to a request. body is the JSON follow-up; key keeps a retried send from adding a second Job.
export const postFollowup = (csrf: string | undefined, id: string, body: string, key: string, version?: string) => api<{ job: Job; replayed: boolean }>(`/v1/threads/${encodeURIComponent(id)}/jobs`, { method: 'POST', headers: { 'Content-Type': 'application/json', 'Idempotency-Key': key, ...(version && { 'Factory-Issue-Version': version }) }, body }, csrf);

export type TicketChanges = ReturnType<typeof useTicketChanges>;

// useTicketChanges changes tickets from a card or from the open ticket: assignee, fields, a move to Working, a check. It shows
// the change at once in both lists and in the open ticket.
export function useTicketChanges({ session, mounted, loginGeneration }: SignedIn, { own: { threads, setThreadReads }, project: { projectThreads, setProjectThreads }, order: { threadReadOrder, savedFields } }: TicketLists, { setThread }: OpenTicket, people: Person[], { readBoard, readBoardAgain, ticketChanged }: LiveTickets) {
  const account = useRef(session.principal_id);
  useLayoutEffect(() => { account.current = session.principal_id; }, [session.principal_id]);
  // Preview a move only over the version it started from. A reassignment, completion
  // or new run wins even while the PUT is still in flight.
  const moving = useRef(new Map<string, { before: Thread; fields: Partial<Thread> }>());
  const [moves, setMoves] = useState(new Map(moving.current));
  function unchanged(row: Thread, before: Thread) {
    return row.id === before.id && row.owner === before.owner && row.updated_at === before.updated_at &&
      requestStatus(row).key === requestStatus(before).key;
  }
  function preview(row: Thread) {
    const move = moves.get(row.id);
    return move && unchanged(row, move.before) ? patchThread(row, move.fields) : row;
  }
  // previewAll shows each ticket where the person just put it.
  const previewAll = (rows: Thread[]) => moves.size ? rows.map(preview) : rows;
  async function work(before: Thread, working: boolean) {
    const { id } = before;
    if (moving.current.has(id)) return;
    const generation = loginGeneration.current;
    const fields: Partial<Thread> = working ? { state: 'working', ...(before.backlog ? { backlog: false } : {}), started_at: new Date().toISOString(), owner_mine: true,
      owner: before.owner || session.principal_id, owner_name: before.owner_name || people.find(p => p.id === session.principal_id)?.name || session.account_name }
      : { state: 'todo', started_at: undefined };
    moving.current.set(id, { before, fields });
    setMoves(new Map(moving.current));
    try {
      // Like /owner, the reply only contains the owner. Read the actual state and start time back.
      const owner = await api<OwnerFields>('/v1/threads/' + encodeURIComponent(id) + '/working', {
        method: 'PUT', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ working, shown: shownAssignment(before), issue_version: working ? before.github_issue?.version : undefined }), signal: AbortSignal.timeout(15000),
      }, session.csrf);
      if (generation !== loginGeneration.current) return;
      // Keep the confirmed move if a list refresh is busy or this ticket is on an older page.
      const order = ++threadReadOrder.current;
      const confirm = (row: Thread) => unchanged(row, before) ? patchThread(row, { ...fields, ...owner }) : row;
      setThread(current => current && confirm(current));
      setThreadReads(rows => rows.map(row => unchanged(row.thread, before) ? { thread: confirm(row.thread), order } : row));
      setProjectThreads(rows => rows.map(confirm));
      notify(working ? 'Moved to Working' : 'Moved to Todo');
      await ticketChanged(id);
    } catch (cause) {
      if (generation !== loginGeneration.current) return;
      const error = cause as ApiError;
      const changed = error.status === 409 || error.status === 404;
      notify(error.code === 'owned_by_other' ? 'Someone else owns this ticket.' : changed ? 'This ticket has changed.' : 'The card was not moved. Check your connection.', 'error');
      // Without an answer the server may still have moved it, so its own state is read back in every case.
      void ticketChanged(id);
    } finally {
      if (moving.current.get(id)?.before === before) {
        moving.current.delete(id);
        setMoves(new Map(moving.current));
      }
    }
  }
  // applyAssignee shows a saved assignee on the open request and on its board cards. An agent that started work moves
  // the request out of Todo, so the list and the open request are read again.
  function applyAssignee(id: string, fields: Partial<Thread>) {
    // A status moves on by itself, so only a plain assignee holds over a read that started earlier.
    (fields.status === undefined ? applySaved : applyFields)(id, fields);
    if (fields.status === undefined && !('owner' in fields && threads.some(row => row.id === id && personWorking(row)))) return;
    void ticketChanged(id);
  }
  const assign = { self: session.principal_id, work: work, pending: new Set(moves.keys()), people, agents: session.agents, csrf: session.csrf || '', changed: applyAssignee, refresh: ticketChanged, saved: applySaved, refused: readBoardAgain, labels: boardLabels([...threads, ...projectThreads]) };
  function applyFields(id: string, fields: Partial<Thread>) {
    // The answer to a write of someone who signed out since must not reach the next person's tickets.
    if (account.current !== session.principal_id) return;
    setThread((current) => current && current.id === id ? patchThread(current, fields) : current);
    setThreadReads((rows) => rows.map((row) => row.thread.id === id ? { ...row, thread: patchThread(row.thread, fields) } : row));
    setProjectThreads((rows) => rows.map((row) => row.id === id ? patchThread(row, fields) : row));
  }

  // applySaved shows a saved assignee, priority, label list or place, and keeps it over reads that started earlier.
  function applySaved(id: string, fields: Partial<Thread>) {
    if (account.current !== session.principal_id) return;
    savedFields.current.set(id, [...savedFields.current.get(id) ?? [], { fields, order: ++threadReadOrder.current }]);
    applyFields(id, fields);
  }

  const boardFollowupAttempt = useRef<{ thread: string; key: string } | null>(null);
  // checkFromBoard asks for a check of a finished request from its card's menu, without opening it. The card has no
  // project, so the request is read first for it. A failed send keeps its key, so a retry cannot add a second Job.
  async function checkFromBoard(id: string) {
    const detail = await api<{ jobs?: Job[] }>(`/v1/threads/${encodeURIComponent(id)}`, {}, session.csrf);
    const specification = [...(detail.jobs ?? [])].reverse().find((job) => job.specification)?.specification;
    if (!specification?.repository) throw new Error('Open the ticket to check this work.');
    const body = JSON.stringify({ repository: specification.repository, task: checkRequestTask });
    if (boardFollowupAttempt.current?.thread !== id) boardFollowupAttempt.current = { thread: id, key: idempotency() };
    try {
      await postFollowup(session.csrf, id, body, boardFollowupAttempt.current!.key);
    } catch (error) {
      if ((error as ApiError).code === 'thread_closed') { readBoard(); throw new Error('This ticket is already completed.', { cause: error }); }
      throw error;
    }
    boardFollowupAttempt.current = null;
    if (!mounted.current) return;
    void ticketChanged(id);
  }

  function reset() {
    moving.current.clear();
    setMoves(new Map());
  }
  return { assign, preview, previewAll, applyFields, checkFromBoard, reset };
}

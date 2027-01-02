import { useEffect, useState } from 'react';
import { confirmLayer } from './layer';
import { announce } from './announcer';
import { notify } from './actions';
import { taskRequest } from './task-plan';
import { startPair } from './ticket-steps';
import type { ThreadRequest } from './thread-board';
import type { Thread } from './thread-card';
import type { TicketRequest } from './request-composer';
import type { Job } from './request-review';
import { FirstRequestOffer, practiceProject } from './first-request';
import { startNextRequestFrom, takeNextStart, type RequestTemplate } from './request-templates';
import { notebookRoute } from './notebooks';
import { startFolder, type ProjectDirectory } from './project-directory';
import { recentFolders } from './repository-field';
import { attachTicketDetails, loadCompose, loadComposeFor } from './draft-storage';
import { api } from './api';
import { shorten } from './recent-requests';
import { pageOf } from './route';
import type { SignedIn } from './use-session';
import type { Address } from './use-address';
import type { TicketLists } from './use-ticket-lists';
import type { OpenTicket } from './use-open-ticket';
import type { LiveTickets } from './use-live-tickets';

export type NewTickets = ReturnType<typeof useNewTickets>;

// useNewTickets sends tickets and opens New ticket, also filled in from a project, a note or saved work.
export function useNewTickets({ session, mounted, loginGeneration }: SignedIn, { route, hash, fullPage, newRequest, setNewRequest }: Address, directory: ProjectDirectory, lists: TicketLists, selectThread: OpenTicket['selectThread'], readBoard: LiveTickets['readBoard']) {
  const { own: { threads, setThreadReads, threadPagination, refreshThreads }, order: { threadReadOrder }, chooseScope } = lists;
  // The request sent from the first-request offer; set, it hides the offer and confirms the send on that request.
  const [firstRequestID, setFirstRequestID] = useState('');
  // The first request's page says it was sent in place, so that send leaves no toast (sentShown).
  async function queueDraft({ details, checker, plan, ...request }: ThreadRequest, key: string, goalID?: string, sentShown = false) {
    const generation = loginGeneration.current;
    const result = await api<{ thread: Thread; job: Job }>('/v1/threads', {
      method: 'POST', headers: { 'Content-Type': 'application/json', 'Idempotency-Key': key }, body: JSON.stringify(plan ? { ...request, tasks: taskRequest(plan) } : checker ? { ...request, agent: undefined, start: false } : request),
    }, session.csrf);
    if (!mounted.current || loginGeneration.current !== generation) return;
    if (checker) {
      try {
        await startPair(result.thread.id, request.agent!, checker, key + '-steps', session.csrf || '');
      } catch {
        void refreshThreads('quiet');
        throw new Error('Ticket saved. Could not confirm the steps. Retry Send from Drafts.');
      }
      if (!mounted.current || loginGeneration.current !== generation) return;
    }
    // The request exists now, so a failed goal attach is reported rather than retried as a new request.
    let attached = true;
    if (goalID) {
      try {
        await api(`/v1/threads/${encodeURIComponent(result.thread.id)}/goal`, { method: 'PUT', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ goal_id: goalID }) }, session.csrf);
      } catch {
        attached = false;
      }
      if (loginGeneration.current !== generation) return;
    }
    const complete = await attachTicketDetails(result.thread, details, session.csrf);
    if (!mounted.current || loginGeneration.current !== generation) return;
    if (!complete) notify('Ticket sent, but some details could not be saved. Check the ticket.', 'error');
    else if (attached) { if (!sentShown) notify(`Sent: ${shorten(request.task)}`, 'note', 'workbench'); }
    else notify('Your ticket was sent, but it could not be added to the goal. Try again from the ticket page.', 'error');
    selectThread(result.thread.id);
    readBoard();
    return result.thread.id;
  }
  // addTicket creates a ticket without a direct run. Once signal ends it, it rejects and reports nothing itself.
  async function addTicket({ details, plan, ...ticket }: TicketRequest, key: string, goalID?: string, signal?: AbortSignal, quiet = false) {
    const generation = loginGeneration.current;
    const result = await api<{ thread: Thread }>('/v1/threads', {
      method: 'POST', headers: { 'Content-Type': 'application/json', 'Idempotency-Key': key }, body: JSON.stringify(plan ? { ...ticket, tasks: taskRequest(plan) } : { ...ticket, start: false }), signal,
    }, session.csrf);
    if (!mounted.current || loginGeneration.current !== generation) return;
    let attached = true;
    if (goalID) {
      try {
        await api(`/v1/threads/${encodeURIComponent(result.thread.id)}/goal`, { method: 'PUT', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ goal_id: goalID }), signal }, session.csrf);
      } catch {
        signal?.throwIfAborted();
        attached = false;
      }
      if (loginGeneration.current !== generation) return;
    }
    // Quick add shows the card right under its field, so it only reads the result out.
    const complete = await attachTicketDetails(result.thread, details, session.csrf, signal);
    signal?.throwIfAborted();
    if (!mounted.current || loginGeneration.current !== generation) return;
    if (!complete) notify('Ticket added, but some details could not be saved. Check the ticket.', 'error');
    else if (attached && quiet) announce(`Added: ${shorten(ticket.task)}`);
    else if (attached) notify(`Added: ${shorten(ticket.task)}`);
    else notify('Your ticket was added, but it could not be added to the goal. Try again from its page.', 'error');
    setThreadReads((rows) => rows.some((row) => row.thread.id === result.thread.id) ? rows : [{ thread: result.thread, order: ++threadReadOrder.current }, ...rows]);
    readBoard();
    if (plan && ticket.start) selectThread(result.thread.id);
  }
  useEffect(() => {
    if (!newRequest) return;
    // Leaving before the board is there drops the saved request too, so it never fills in a later New request.
    if (!session.authenticated || pageOf(window.location.hash) !== 'workbench') {
      takeNextStart();
      setNewRequest(false);
      return;
    }
    const open = !fullPage && route === 'workbench' && document.getElementById('board-new-request');
    if (!open) return;
    open.click();
    setNewRequest(false);
  }, [newRequest, route, hash, fullPage, session.authenticated, setNewRequest]);

  // openSavedRequest opens New request filled in from a saved one. Text not sent yet is replaced only on a yes.
  async function openSavedRequest(template: RequestTemplate) {
    const unsent = loadCompose();
    const replaces = unsent.trim() && unsent !== template.task || loadComposeFor().plan?.some(task => task.text.trim());
    if (replaces && !(await confirmLayer({ title: 'Replace your unsent ticket?', body: 'New ticket still holds text you typed earlier.', action: 'Replace', danger: true }))) return;
    startNextRequestFrom(template);
    openNewRequest();
  }
  // A request begun on a project's page or in one of its notebooks starts in that project.
  function newRequestHere() {
    const open = route === 'notebook' ? notebookRoute(hash).name : '';
    const project = open ? directory.projects.find(({ folders }) => folders.includes(open)) : directory.current;
    const start = open || (project && startFolder(project, directory.folderOf, recentFolders(session.principal_id)));
    if (start && session.repositories?.includes(start)) startNextRequestFrom({ project: start, folders: project?.folders ?? [start] });
    openNewRequest();
  }
  function openNewRequest() {
    chooseScope('mine');
    setNewRequest(true);
    window.location.hash = 'workbench';
  }

  // A new operator with a ready agent and no requests is offered one ready-made request to the practice project.
  // Where this server keeps projects, a person makes their own instead.
  // The first successful read sets depth to zero until someone loads older tickets.
  const firstRequest = session.role === 'operator' && session.execution_ready === true && !firstRequestID && directory.read && !directory.editable && 'depth' in threadPagination
    && threads.length === 0 && (session.repositories ?? []).includes(practiceProject)
    ? <FirstRequestOffer step={route === 'workbench'} onSend={async (task, key) => {
      setFirstRequestID(await queueDraft({ repository: practiceProject, task }, key, undefined, true) ?? '');
    }}/> : null;
  const reset = () => setFirstRequestID('');
  return { queueDraft, addTicket, openNewRequest, newRequestHere, openSavedRequest, firstRequestID, firstRequest, reset };
}

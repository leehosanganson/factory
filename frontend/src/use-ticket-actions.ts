import { useCallback, useRef } from 'react';
import { announce } from './announcer';
import { notify, runAction } from './actions';
import { answerPending, requestStatus } from './status';
import { commentFailure, nextSequence, removeStoredComment, storeComment, ticketWrites, type CommentDraft, type CommentWrite } from './ticket-writes';
import type { Entry } from './discussion-rows';
import type { Job, ApproveOutcome } from './request-review';
import { documentsResult } from './run-checks';
import type { EntryPage } from './discussion';
import { api, idempotency, type ApiError } from './api';
import type { SignedIn } from './use-session';
import type { OpenTicket } from './use-open-ticket';
import type { LiveTickets } from './use-live-tickets';
import { postFollowup } from './use-ticket-changes';

export type TicketActions = ReturnType<typeof useTicketActions>;

// useTicketActions sends what a person writes and decides on the open ticket.
export function useTicketActions({ session, mounted }: SignedIn, { thread, threadJobs, threadPending, setThreadPending, activeThreadID, threadMutationGeneration, inspectThread }: OpenTicket, { readBoard, ticketChanged }: LiveTickets) {
  const appendAttempt = useRef<{ thread: string; fingerprint: string; key: string } | null>(null);
  const readEntries = useCallback((id: string, cursor: string, signal: AbortSignal) =>
    api<EntryPage>('/v1/threads/' + encodeURIComponent(id) + '/entries?limit=100' + (cursor ? '&after=' + encodeURIComponent(cursor) : ''), { signal }), []);
  function sendComment(comment: CommentDraft | CommentWrite) {
    if (!thread || activeThreadID.current !== thread.id || threadPending || !mounted.current) return false;
    const id = thread.id;
    const author = session.principal_id ?? '';
    const retry = 'key' in comment ? comment : undefined;
    if (retry && (retry.author !== author || retry.id !== id || !retry.reason || !ticketWrites.snapshot().includes(retry))) return false;
    const row: CommentWrite = retry ? { ...retry, reason: undefined } : {
      ...comment, id, author, key: idempotency(), sequence: nextSequence(),
    };
    storeComment(row);
    void ticketWrites.enqueue(row, signal => api<{ entry?: Entry; started_job_id?: string }>(
      '/v1/threads/' + encodeURIComponent(id) + '/comments', {
        signal, method: 'POST', headers: { 'Content-Type': 'application/json', 'Idempotency-Key': 'comment:' + row.key },
        body: JSON.stringify({ body: row.body, steer_job_id: row.steerJob, reply_only: row.replyOnly || undefined, issue_version: row.starting ? thread.github_issue?.version : undefined, start: thread.github_issue && !row.starting ? false : undefined }),
      }, session.csrf), {
      retry,
      saved: result => {
        removeStoredComment(row);
        if (ticketWrites.snapshot().includes(row)) {
          if (result.started_job_id) notify(answerPending(thread) ? 'Answer sent.' : 'Follow-up sent.');
          else announce(row.steerJob ? 'Note saved.' : 'Comment added.');
        }
        void ticketChanged(id);
        // Keep the returned entry visible until a timeline read catches up.
        if (result.entry?.id) return { ...row, saved: { ...result.entry, client_id: row.key } };
      },
      failed: error => {
        if (!ticketWrites.snapshot().includes(row)) return;
        if ((error as ApiError).code === 'issue_changed' && activeThreadID.current === id) void inspectThread(id);
        const reason = commentFailure(error as ApiError);
        const failed = { ...row, reason };
        storeComment(failed);
        announce('Not sent. ' + reason + '. Try again or discard.', 'assertive');
        return failed;
      },
    }).catch(() => { /* The comment itself shows the refusal. */ });
    return true;
  }
  async function sendInstruction(text: string, key: string, steerJob: string) {
    if (!thread || activeThreadID.current !== thread.id || threadPending) return false;
    const id = thread.id;
    setThreadPending(true);
    try {
      const outcome = await runAction({
        label: (result) => {
          if (result.started_job_id && result.already_finished) return 'It had already finished, so your message was sent as a follow-up.';
          return result.started_job_id ? 'Follow-up sent.' : 'Instructions saved.';
        },
        run: () => api<{ started_job_id?: string; already_finished?: boolean }>('/v1/threads/' + encodeURIComponent(id) + '/comments', {
          method: 'POST', headers: { 'Content-Type': 'application/json', 'Idempotency-Key': key }, body: JSON.stringify({ body: text, steer_job_id: steerJob, stop: true, issue_version: thread.github_issue?.version }),
        }, session.csrf),
      });
      if (!outcome.ok) return false;
      if (activeThreadID.current === id && mounted.current) {
        threadMutationGeneration.current++;
        await inspectThread(id);
        readBoard();
      }
      return true;
    } finally { if (activeThreadID.current === id && mounted.current) setThreadPending(false); }
  }
  // Start again, Check and Stop and send are explicit Job actions, not comments.
  async function sendFollowup(input: { repository: string; task?: string; agent?: string }, notice?: string, updateOf?: string): Promise<boolean> {
    if (!thread || activeThreadID.current !== thread.id || requestStatus(thread).key === 'done' || threadPending) return false;
    const fingerprint = JSON.stringify({ ...input, update_of: updateOf });
    if (!appendAttempt.current || appendAttempt.current.thread !== thread.id || appendAttempt.current.fingerprint !== fingerprint) appendAttempt.current = { thread: thread.id, fingerprint, key: idempotency() };
    const latest = threadJobs.at(-1);
    if (updateOf && !latest) return false;
    const id = thread.id; const key = updateOf && latest ? 'update-' + latest.id : appendAttempt.current.key; setThreadPending(true);
    try {
      const outcome = await runAction({
        label: (result) => notice ?? (result.replayed ? 'That follow-up was already sent.' : 'Follow-up sent.'),
        run: async () => {
          try { return await postFollowup(session.csrf, id, fingerprint, key, thread.github_issue?.version); }
          catch (error) {
            if ((error as ApiError).code !== 'thread_closed') throw error;
            if (activeThreadID.current === id && mounted.current) await inspectThread(id);
            throw new Error('This ticket is already completed. Its current state has been refreshed.', { cause: error });
          }
        },
      });
      if (!outcome.ok) return false;

      if (activeThreadID.current === id && mounted.current) {
        threadMutationGeneration.current++;
        appendAttempt.current = null;
        await inspectThread(id);
        readBoard();
      }
      return true;
    } finally { if (activeThreadID.current === id && mounted.current) setThreadPending(false); }
  }
  async function completeThread() {
    if (!thread || requestStatus(thread).key === 'done' || threadPending) return; const id = thread.id; setThreadPending(true);
    try {
      const outcome = await runAction({
        label: 'Ticket marked complete.',
        run: async () => {
          try { await api(`/v1/threads/${encodeURIComponent(id)}/complete`, { method: 'POST' }, session.csrf); }
          catch (error) {
            if ((error as ApiError).code !== 'thread_closed') throw error;
            if (activeThreadID.current === id && mounted.current) await inspectThread(id);
            throw new Error('This ticket is already completed. Its current state has been refreshed.', { cause: error });
          }
        },
      });
      if (outcome.ok && activeThreadID.current === id && mounted.current) { threadMutationGeneration.current++; await inspectThread(id); }
    } finally { if (activeThreadID.current === id && mounted.current) setThreadPending(false); }
  }
  // A folder approval is queued. The normal ticket refresh reads the Worker's outcome.
  async function approveThread(wanted: () => boolean, result: Job, latestID: string): Promise<ApproveOutcome> {
    if (!thread || requestStatus(thread).key === 'done') return { ok: false, code: 'thread_closed', message: 'This ticket is already completed.' };
    const id = thread.id; setThreadPending(true);
    const documents = documentsResult(result);
    try {
      const outcome = await runAction({
        inlineFailure: true, wanted,
        label: (answer) => answer.applying ? 'Approval sent' : documents ? 'Approved.' : answer.merged ? `Approved. Pull request #${result.pull_request?.number} merged.` : 'Approved. Ticket marked as done.',
        run: async () => {
          const branch = result.folder_result?.other_branch?.open;
          const base = result.pull_request?.review?.base;
          const version = thread.github_issue?.version;
          const headers = latestID ? { ...(version && { 'Factory-Issue-Version': version }), 'If-Match': '"' + latestID + '"', ...(base && { 'Factory-Expected-Base': encodeURIComponent(base) }), ...(branch && { 'Factory-Open-Branch': encodeURIComponent(branch) }) } : undefined;
          return api<{ applying?: boolean; merged?: boolean }>(`/v1/threads/${encodeURIComponent(id)}/merge`, { method: 'POST', headers }, session.csrf);
        },
      });
      if (!outcome.ok) {
        const error = outcome.error as ApiError;
        // Not awaited, so the row has the refusal before it names the new destination.
        if ((error.code === 'base_changed' || error.code === 'issue_changed' || error.code === 'behind' || error.code === 'comparison_unavailable') && activeThreadID.current === id && mounted.current) void inspectThread(id);
        return { ok: false, code: error.code ?? '', message: error.code ? error.message : result.folder_result?.can_approve ? 'Check the project before retrying. Factory did not respond.' : result.can_accept ? 'Factory did not respond. Refresh the ticket before trying again.' : 'Factory could not reach GitHub. Try again in a minute.' };
      }
      if (activeThreadID.current === id && mounted.current) {
        threadMutationGeneration.current++;
        await inspectThread(id);
        readBoard();
      }
      return { ok: true };
    } finally { if (activeThreadID.current === id && mounted.current) setThreadPending(false); }
  }

  function reset() {
    appendAttempt.current = null;
  }
  return { readEntries, sendComment, sendInstruction, sendFollowup, completeThread, approveThread, reset };
}

import { useRef, useState } from 'react';
import { api, idempotency } from './api';
import { runAction, sameSession } from './actions';
import { approvalDoubts, approvalEffect } from './approve-question';
import { useChangeRequest } from './change-request';
import { loadLineNotes } from './draft-storage';
import { Icon } from './icons';
import { confirmLayer } from './layer';
import type { Job } from './request-review';
import { isNotebookJob } from './run-checks';
import { requestStatus } from './status';
import type { Thread } from './thread-card';

type Props = { thread: Thread; csrf: string; refresh: () => Promise<boolean> };

export function CardApproval({ thread, csrf, refresh }: Props) {
  const [busy, setBusy] = useState(false);
  const change = useChangeRequest();
  async function approve() {
    if (busy) return;
    setBusy(true);
    const current = sameSession();
    const path = `/v1/threads/${encodeURIComponent(thread.id)}`;
    try {
      // The list doesn't say which change would be applied. Check the actual result before asking.
      const detail = await api<{ thread: Thread; jobs?: Job[]; read_only?: boolean }>(path);
      if (!current()) return;
      const latest = detail.jobs?.at(-1);
      const job = detail.jobs?.find(item => item.folder_result?.can_approve || item.pull_request?.can_merge) ?? latest;
      if (!latest || !job || detail.read_only || requestStatus(detail.thread).key !== 'review' || job.status !== 'succeeded' || isNotebookJob(job) ||
          !(job.folder_result?.can_approve || job.pull_request?.can_merge || (!job.awaiting_answer && job.can_accept))) {
        await confirmLayer({ title: 'Approval unavailable', body: 'Check the latest result in the ticket.', action: 'OK' });
        return;
      }
      const doubts = approvalDoubts(job, loadLineNotes(thread.id).length);
      const yes = await confirmLayer({ title: doubts.length ? 'Approve anyway?' : 'Approve this result?',
        body: [detail.thread.title || detail.thread.task, ...doubts, approvalEffect(job, change.label)].join(' '), action: doubts.length ? 'Approve anyway' : 'Approve' });
      if (!yes || !current()) return;
      await runAction({ label: result => result.applying ? 'Approval sent' : 'Approved.',
        run: () => api<{ applying?: boolean }>(`${path}/merge`, { method: 'POST', headers: { 'If-Match': `"${latest.id}"`, ...(job.folder_result?.other_branch && { 'Factory-Open-Branch': encodeURIComponent(job.folder_result.other_branch.open) }) } }, csrf) });
      if (current()) void refresh();
    } catch {
      if (current()) await confirmLayer({ title: 'Could not read the result', body: 'Refresh the board and try again.', action: 'OK' });
    } finally { setBusy(false); }
  }
  return <button type="button" className="card-approve" aria-busy={busy || undefined} aria-label="Approve" aria-disabled={busy} onClick={approve}>{busy ? 'Checking…' : 'Approve'}</button>;
}

export function CardReply({ thread, csrf, refresh, close }: Props & { close: () => void }) {
  const [text, setText] = useState('');
  const [busy, setBusy] = useState(false);
  const attempt = useRef<{ body: string; key: string } | null>(null);
  async function send() {
    const body = text.trim();
    if (busy || !body) return;
    setBusy(true);
    const current = sameSession();
    if (attempt.current?.body !== body) attempt.current = { body, key: idempotency() };
    const key = attempt.current.key;
    const result = await runAction({ label: reply => reply.started_job_id ? 'Answer sent.' : 'Comment added.',
      run: () => api<{ started_job_id?: string }>(`/v1/threads/${encodeURIComponent(thread.id)}/comments`, {
        method: 'POST', headers: { 'Content-Type': 'application/json', 'Idempotency-Key': key }, body: JSON.stringify({ body }),
      }, csrf) });
    setBusy(false);
    if (result.ok && current()) { close(); void refresh(); }
  }
  return <form className="card-reply" onSubmit={event => { event.preventDefault(); void send(); }}
    onKeyDown={event => { if (!busy && event.key === 'Escape') { event.stopPropagation(); close(); } }}>
    <input autoFocus aria-label="Your answer" placeholder="Your answer" value={text} disabled={busy} onChange={event => setText(event.target.value)}/>
    <button className="icon-action" type="submit" disabled={!text.trim() || busy} aria-label="Send answer"><Icon name="send"/></button>
  </form>;
}

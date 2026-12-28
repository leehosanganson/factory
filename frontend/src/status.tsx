import { Icon } from './icons';

export function StateMark({ state }: { state: StatusKey }) {
  if (state === 'needs_you') return <svg aria-hidden="true" className="state-needs_you" width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeLinecap="round" strokeLinejoin="round" strokeWidth="2">
    <path d="M4 21l1-5a9 9 0 1 1 4 4ZM10 9a2.2 2.2 0 1 1 3 2l-1 1v.5M12 16h.1"/>
  </svg>;
  return <Icon name={statuses[state].icon} className={`state-${state}`}/>;
}

// statuses is the one vocabulary for a request's state: every screen that shows a request or job status uses these words, icons and tones.
export const statuses = {
  todo: { word: 'Todo', icon: 'todo', tone: 'muted' },
  needs_you: { word: 'Needs you', icon: 'bubble', tone: 'warn' },
  working: { word: 'Working', icon: 'progress', tone: 'accent' },
  queued: { word: 'Queued', icon: 'clock', tone: 'muted' },
  review: { word: 'Ready to review', icon: 'eye', tone: 'review' },
  done: { word: 'Done', icon: 'checkCircle', tone: 'ok' },
  stopped: { word: 'Stopped', icon: 'stop', tone: 'neutral' },
  failed: { word: 'Run failed', icon: 'failed', tone: 'bad' },
} as const;

export type StatusKey = keyof typeof statuses;
export type Status = Omit<(typeof statuses)[StatusKey], 'word'> & { key: StatusKey; word: string };

// statusEntry is one row of the table with its key.
export const statusEntry = (key: StatusKey): Status => ({ key, ...statuses[key] });

// DeliveryFields are the parts of finished but undelivered work that decide who can act on it.
export type DeliveryFields = { state: string; can_retry?: boolean; can_check?: boolean; can_allow?: boolean; commit?: string; computer?: { online: boolean } };

// RequestFields are the request fields that decide its status. A goal row or a notification carries only some of them.
export type RequestFields = { delivery?: string | DeliveryFields; state?: string; status: string; outcome?: string; queued?: boolean; stopping?: boolean; completed_at?: string };

// Older servers omit state. Keep this fallback in step with jobs.DeriveThreadState.
export function requestStatus(request: RequestFields): Status {
  if (!request.completed_at && typeof request.delivery === 'object' && request.delivery) return statusEntry(request.delivery.state === 'sending' ? 'working' : 'needs_you');
  if (request.state && Object.hasOwn(statuses, request.state)) return statusEntry(request.state as StatusKey);
  if (request.completed_at) return statusEntry('done');
  if (request.outcome === 'failed') return statusEntry('failed');
  if (request.outcome === 'stopped' || request.stopping) return statusEntry('stopped');
  if (request.status === 'needs_answer' || request.status === 'need_attention') return statusEntry('needs_you');
  if (request.status === 'todo') return statusEntry('todo');
  if (request.status === 'done') return statusEntry('review');
  if (request.queued || request.status !== 'in_progress') return statusEntry('queued');
  return statusEntry('working');
}

// Only a question, not an interrupted run, can be answered.
export const answerPending = (request: RequestFields) => requestStatus(request).key === 'needs_you' && request.status === 'needs_answer';

// JobFields are the fields of one run (a Job) that decide its status.
export type JobFields = { status: string; interrupted?: boolean; stopping?: boolean; awaiting_answer?: unknown; request_status?: string; request_closed?: boolean };

// jobStatus names one run's status in the same words. A run that a restart cut off failed; a finished run is Done.
// The operator's run list marks the newest run of a request with the request's own state, so a finished run that
// waits for an answer or a review reads as it does on the board.
export function jobStatus(job: JobFields): Status {
  if (job.status === 'succeeded' && job.request_status) return requestStatus({ status: job.request_status, completed_at: job.request_closed ? 'closed' : undefined });
  if (job.status === 'running' && job.request_status === 'need_attention') return statusEntry('needs_you');
  if (job.interrupted || job.status === 'failed') return statusEntry('failed');
  if (job.stopping || job.status === 'canceled') return statusEntry('stopped');
  if (job.status === 'succeeded') return statusEntry('done');
  if (job.status === 'running') return statusEntry(job.awaiting_answer ? 'needs_you' : 'working');
  return statusEntry('queued');
}

// StatusChip is the one status chip: the status word, coloured by its tone. The icon stands in lane headings only.
export function StatusChip({ status, className, title, as: Tag = 'span' }: { status: Status; className?: string; title?: string; as?: 'span' | 'p' }) {
  return <Tag className={'status-chip' + (className ? ' ' + className : '')} data-status={status.key} data-tone={status.tone} title={title}>
    {status.word}
  </Tag>;
}

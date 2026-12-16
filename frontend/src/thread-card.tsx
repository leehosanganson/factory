import { useContext, type Ref } from 'react';
import { useChangeRequest } from './change-request';
import { FolderProjectsContext, repositoryLabel } from './repository-field';
import { DueLine } from './thread-due-date';

// mine is false for a teammate's request in the project listing; those rows are read-only and carry the project alias.
export type Thread = { id: string; title?: string; status: string; outcome?: 'failed' | 'stopped'; failure_reason?: string; agent?: string; stopping?: boolean; queued?: boolean; check?: string; check_count?: number; created_at: string; updated_at: string; completed_at?: string; mine?: boolean; project?: string; pull_request?: { url: string; number: number }; delivery?: 'folder' | 'download'; owner?: string; owner_name?: string; owner_mine?: boolean; due_date?: string };

// threadLabel is the card text: the owner-visible title, or the day the request was made when no title is visible.
export function threadLabel(thread: Pick<Thread, 'title' | 'created_at'>) {
  return thread.title || `Request from ${new Date(thread.created_at).toLocaleString()}`;
}

const statusNames: Record<string, string> = { in_progress: 'Working', need_attention: 'Needs your attention', needs_answer: 'Needs your answer', done: 'Finished', queued: 'Waiting to start', running: 'Running', succeeded: 'Done', failed: 'Failed', canceled: 'Canceled' };
// statusWords turns a server status code into words; unknown codes stay as sent.
export const statusWords = (status: string) => statusNames[status] ?? status;
// finishedCheckWords names a finished request whose check is not a clean pass, keyed by the server's check value.
const finishedCheckWords: Record<string, string> = { not_checked: 'Finished, not checked', check_failed: 'Finished, a check failed' };
// passedCheck is the server's check value for a finished request whose checks all passed.
const passedCheck = 'passed';
// finishedPassedWords names a clean pass with its number of checks, like the request page's check line.
const finishedPassedWords = (count?: number) => !count ? 'Finished, checks passed' : count === 1 ? 'Finished, 1 check passed' : `Finished, all ${count} checks passed`;
// threadWords is the request's status in words. A stop being applied reads Stopping, and a request whose latest Job still waits for a Worker reads Waiting to start, never Working. A finished request with a check warning reads Finished, not checked or Finished, a check failed, and one whose checks all passed says how many passed.
export const threadWords = (thread: Pick<Thread, 'status' | 'stopping' | 'queued' | 'check' | 'check_count'>) => thread.stopping ? 'Stopping' : thread.queued && thread.status === 'in_progress' ? 'Waiting to start' : thread.status === 'done' && thread.check === passedCheck ? finishedPassedWords(thread.check_count) : thread.status === 'done' && thread.check ? finishedCheckWords[thread.check] ?? statusWords(thread.status) : statusWords(thread.status);
const checkWarned = (thread: Pick<Thread, 'status' | 'check'>) => thread.status === 'done' && !!thread.check && thread.check !== passedCheck;
const checkPassed = (thread: Pick<Thread, 'status' | 'check'>) => thread.status === 'done' && thread.check === passedCheck;
// canAskCheck matches the request page's check button: the owner's own open request whose finished work was not checked or did not pass.
const canAskCheck = (thread: Thread) => checkWarned(thread) && thread.mine !== false && !thread.completed_at;

// CardDelivery says where a finished request's newest change went, like the request page's delivery line. The
// server sends the pull request and the delivery to the owner only, so a teammate's card shows neither.
function CardDelivery({ thread }: { thread: Thread }) {
  const cr = useChangeRequest();
  if (thread.pull_request && /^https:\/\//.test(thread.pull_request.url)) return <a className="ticket-pr-link" href={thread.pull_request.url} target="_blank" rel="noreferrer noopener">{cr.label(thread.pull_request.number)}</a>;
  if (thread.delivery === 'folder') return <span className="ticket-meta ticket-delivery">Saved in your projects folder</span>;
  if (thread.delivery === 'download') return <span className="ticket-meta ticket-delivery">Ready to download</span>;
  return null;
}

// A failed request needs its owner until they close it; a teammate cannot act on it, so it sits in Done for them.
export function threadLane(thread: Pick<Thread, 'status' | 'outcome' | 'completed_at' | 'mine'>) {
  if (thread.outcome === 'failed') return thread.completed_at || thread.mine === false ? 'done' : 'attention';
  if (thread.outcome === 'stopped') return 'done';
  switch (thread.status) {
    case 'needs_answer':
    case 'need_attention': return 'attention';
    case 'in_progress': return 'work';
    case 'done': return thread.completed_at ? 'done' : 'finished';
    default: return 'unknown';
  }
}

function updatedAgo(date: Date) {
  const minutes = Math.floor((Date.now() - date.getTime()) / 60000);
  if (minutes < 1) return 'Just now';
  if (minutes < 60) return minutes + 'm ago';
  if (minutes < 1440) return Math.floor(minutes / 60) + 'h ago';
  return Math.floor(minutes / 1440) + 'd ago';
}

export function Face({ name, agent = false }: { name: string; agent?: boolean }) {
  const initials = name.trim().split(/\s+/).slice(0, agent ? 1 : 2).map(word => Array.from(word)[0]).join('').toUpperCase();
  return <span className="ticket-face" aria-hidden="true">{initials}</span>;
}

export function ThreadCard({ thread, selected, registerTicket, onSelect, onCheck, asking, error, agentLabel }: {
  thread: Thread; selected: boolean; registerTicket: Ref<HTMLButtonElement>; onSelect: (id: string) => void;
  onCheck?: (id: string) => void; asking: string | null; error?: string; agentLabel?: string;
}) {
  const folders = useContext(FolderProjectsContext);
  const teammate = thread.mine === false;
  const owner = thread.owner && (thread.owner_name || thread.owner);
  const updated = new Date(thread.updated_at);
  const failed = thread.outcome === 'failed';
  const stopped = thread.outcome === 'stopped';
  const reason = !teammate && thread.failure_reason;
  const agent = !teammate && (agentLabel || thread.agent);
  const lane = threadLane(thread);
  const badge = failed ? 'is-failed' : stopped ? 'is-stopped' : thread.status === 'needs_answer' ? 'ticket-badge-answer' : checkWarned(thread) ? 'ticket-badge-check' : checkPassed(thread) ? 'ticket-badge-passed' : '';
  return <article className={`ticket${selected ? ' is-selected' : ''}${teammate ? ' is-teammate' : ''}`}>
    <div className="ticket-context">
      {thread.project && <span>{repositoryLabel(thread.project, folders)}</span>}
      <time className="ticket-when" dateTime={thread.updated_at} title={updated.toLocaleString()}>{updatedAgo(updated)}</time>
    </div>
    <button type="button" className="ticket-open thread-select" data-thread-id={thread.id} aria-pressed={selected} ref={registerTicket} onClick={() => onSelect(thread.id)}><span>{threadLabel(thread)}</span></button>
    <div className="ticket-label">
      <span className={`ticket-state ${badge}`}>{failed ? (reason ? 'Failed: ' + reason : 'Failed') : stopped ? 'Stopped' : threadWords(thread)}</span>
      {teammate && <span className="teammate-pill">Teammate</span>}
      {!teammate && thread.status === 'done' && <CardDelivery thread={thread}/>}
    </div>
    <DueLine due={thread.due_date} done={thread.status === 'done'} />
    <div className="ticket-people">
      <span className="ticket-owner">{owner && <Face name={owner}/>}<span>{owner ? owner + (thread.owner_mine ? ' (you)' : '') : 'No owner'}</span></span>
      {agent && lane === 'work' && <span className="ticket-agent"><Face name={agent} agent/><span>{agent}</span></span>}
    </div>
    {onCheck && canAskCheck(thread) && <div className="ticket-actions ticket-check">
      <button type="button" className="secondary" aria-disabled={asking !== null} onClick={() => onCheck(thread.id)}>{asking === thread.id ? 'Asking…' : 'Ask Factory to check this'}</button>
      {error && <p className="draft-error" role="alert">{error}</p>}
    </div>}
  </article>;
}

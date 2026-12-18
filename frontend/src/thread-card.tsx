import { useContext, useEffect, useRef, useState, type Ref } from 'react';
import { useChangeRequest } from './change-request';
import { FolderProjectsContext, repositoryLabel } from './repository-field';
import { Icon, IconButton, IconLink } from './icons';
import { DueLine } from './thread-due-date';

// mine is false for a teammate's request in the project listing; those rows are read-only and carry the project alias.
export type Thread = { id: string; title?: string; status: string; outcome?: 'failed' | 'stopped'; failure_reason?: string; agent?: string; stopping?: boolean; queued?: boolean; check?: string; check_count?: number; created_at: string; updated_at: string; completed_at?: string; mine?: boolean; project?: string; pull_request?: { url: string; number: number }; delivery?: 'folder' | 'download'; owner?: string; owner_name?: string; owner_mine?: boolean; due_date?: string };

// threadLabel is the card text: the owner-visible title, or the day the request was made when no title is visible.
export function threadLabel(thread: Pick<Thread, 'title' | 'created_at'>) {
  return thread.title || `Request from ${new Date(thread.created_at).toLocaleString()}`;
}

const statusNames: Record<string, string> = { in_progress: 'Working', need_attention: 'Needs your attention', needs_answer: 'Needs your answer', done: 'Ready to review', queued: 'Waiting to start', running: 'Running', succeeded: 'Done', failed: 'Failed', canceled: 'Canceled' };
// statusWords turns a server status code into words; unknown codes stay as sent.
export const statusWords = (status: string) => statusNames[status] ?? status;
const passedCheck = 'passed';
const checkLabels: Record<string, string> = { not_checked: 'not checked', check_failed: 'a check failed' };
export function threadWords(thread: Pick<Thread, 'status' | 'stopping' | 'queued' | 'check' | 'check_count' | 'completed_at'>) {
  if (thread.stopping) return 'Stopping';
  if (thread.queued && thread.status === 'in_progress') return 'Waiting to start';
  if (thread.status !== 'done') return statusWords(thread.status);
  const state = thread.completed_at ? 'Finished' : statusWords(thread.status);
  const count = thread.check_count;
  if (thread.check === passedCheck) {
    const passed = !count ? 'checks passed' : count === 1 ? '1 check passed' : `all ${count} checks passed`;
    return `${state}, ${passed}`;
  }
  const warning = thread.check && checkLabels[thread.check];
  return warning ? `${state}, ${warning}` : state;
}
const checkWarned = (thread: Pick<Thread, 'status' | 'check'>) => thread.status === 'done' && !!thread.check && thread.check !== passedCheck;
const checkPassed = (thread: Pick<Thread, 'status' | 'check'>) => thread.status === 'done' && thread.check === passedCheck;
// canAskCheck matches the request page's check button: the owner's own open request whose finished work was not checked or did not pass.
const canAskCheck = (thread: Thread) => checkWarned(thread) && thread.mine !== false && !thread.completed_at;

export type CardAction = 'answer' | 'followup' | 'stop' | 'owner' | 'due';
export type SelectCard = (id: string, action?: CardAction) => void;

function cardStatus(thread: Thread) {
  if (thread.outcome === 'failed') return ['failed', 'Failed'] as const;
  if (thread.outcome === 'stopped') return ['stop', 'Stopped'] as const;
  if (thread.stopping) return ['stop', 'Stopping'] as const;
  if (thread.queued) return ['clock', 'Queued'] as const;
  if (thread.status === 'needs_answer') return ['question', 'Answer'] as const;
  if (thread.status === 'need_attention') return ['question', 'Needs you'] as const;
  if (thread.status === 'in_progress') return ['progress', 'Working'] as const;
  if (checkPassed(thread)) return ['checkCircle', thread.check_count ? thread.check_count + ' passed' : 'Passed'] as const;
  if (thread.check === 'check_failed') return ['failed', 'Check failed'] as const;
  if (thread.check === 'not_checked') return ['clock', 'Unchecked'] as const;
  if (thread.completed_at) return ['checkCircle', 'Done'] as const;
  return ['eye', thread.status === 'done' ? 'Review' : statusWords(thread.status)] as const;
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

export function updatedAgo(date: Date) {
  const minutes = Math.floor((Date.now() - date.getTime()) / 60000);
  if (minutes < 1) return 'Just now';
  if (minutes < 60) return minutes + 'm ago';
  if (minutes < 1440) return Math.floor(minutes / 60) + 'h ago';
  return Math.floor(minutes / 1440) + 'd ago';
}

export function Face({ name, agent = false }: { name: string; agent?: boolean }) {
  const initials = name.trim().split(/\s+/).slice(0, agent ? 1 : 2).map(word => Array.from(word)[0]).join('').toUpperCase();
  return <span className={agent ? 'ticket-face agent-face' : 'ticket-face'} aria-hidden="true">{initials}</span>;
}

export function AgentChip({ name, avatarOnly = false }: { name: string; avatarOnly?: boolean }) {
  return <span className="ticket-agent" role="img" aria-label={name}>
    <Face name={name} agent/>
    {!avatarOnly && <span className="agent-name">{name}</span>}
  </span>;
}

export function ThreadCard({ thread, selected, registerTicket, onSelect, onCheck, asking, error, agentLabel, showProject, submitter }: {
  thread: Thread; selected: boolean; registerTicket: Ref<HTMLButtonElement>; onSelect: SelectCard;
  onCheck?: (id: string) => void; asking: string | null; error?: string; agentLabel?: string; showProject: boolean; submitter: boolean;
}) {
  const folders = useContext(FolderProjectsContext);
  const cr = useChangeRequest();
  const teammate = thread.mine === false;
  const owner = thread.owner && (thread.owner_name || thread.owner);
  const ownerLabel = owner + (thread.owner_mine ? ' (you)' : '');
  const updated = new Date(thread.updated_at);
  const lane = threadLane(thread);
  const live = lane === 'work' && !thread.queued && !thread.stopping;
  const [icon, status] = cardStatus(thread);
  const badge = icon === 'failed' ? 'is-failed' : checkWarned(thread) ? 'ticket-badge-check' : checkPassed(thread) ? 'ticket-badge-passed' : '';
  const open = !teammate && !thread.completed_at && !thread.stopping;
  const answer = thread.status === 'needs_answer';
  const pr = !teammate && thread.pull_request;
  const [revealed, setRevealed] = useState(false);
  const card = useRef<HTMLElement>(null);
  const start = useRef<{ id: number; x: number; y: number } | null>(null);
  const swiped = useRef(false);
  useEffect(() => {
    if (!revealed) return;
    function dismiss(event: Event) {
      if (!card.current?.contains(event.target as Node)) setRevealed(false);
    }
    document.addEventListener('pointerdown', dismiss);
    document.addEventListener('focusin', dismiss);
    return () => {
      document.removeEventListener('pointerdown', dismiss);
      document.removeEventListener('focusin', dismiss);
    };
  }, [revealed]);

  function select(action?: CardAction) {
    setRevealed(false);
    onSelect(thread.id, action);
  }
  return <article ref={card} aria-label={teammate ? "Teammate's request" : undefined}
    className={`ticket request-card${selected ? ' is-selected' : ''}${teammate ? ' is-teammate' : ''}`} data-revealed={revealed}
    onPointerDown={event => {
      swiped.current = false;
      // A mouse gets the tray on hover, so only touch and pen swipe.
      if (event.pointerType === 'mouse' || event.button !== 0 || (event.target as Element).closest('.card-tools')) return;
      start.current = { id: event.pointerId, x: event.clientX, y: event.clientY };
      const button = event.currentTarget.querySelector('button')!;
      try { button.setPointerCapture(event.pointerId); } catch { /* best-effort: throws when the pointer is no longer active */ }
    }}
    onPointerCancel={() => { start.current = null; }}
    onPointerUp={event => {
      const from = start.current;
      start.current = null;
      if (!from || from.id !== event.pointerId) return;
      const dx = event.clientX - from.x;
      if (Math.abs(dx) < 60 || Math.abs(dx) <= Math.abs(event.clientY - from.y)) return;
      swiped.current = true;
      if (dx > 0) select();
      else setRevealed(true);
    }}
    onClickCapture={event => {
      // A touch swipe can still produce a click on the title or newly revealed tray.
      if (swiped.current && event.detail) { event.preventDefault(); event.stopPropagation(); }
    }}>
    <button type="button" className="ticket-open thread-select" data-thread-id={thread.id} aria-pressed={selected} ref={registerTicket} onClick={() => select()}><span>{threadLabel(thread)}</span></button>
    {(!teammate || thread.owner_mine) && <div className="card-tools" role="group" aria-label="Request actions">
      {pr && pr.url.startsWith('https://') && <IconLink icon="external" className="ticket-pr-link" label={cr.label(pr.number)} title={cr.open(pr.number)} href={pr.url} target="_blank" rel="noreferrer noopener"/>}
      {open && answer && submitter && <IconButton icon="reply" title="Answer" label="Answer" onClick={() => select('answer')}/>}
      {open && !answer && <IconButton icon="reply" title="Send back" label="Send back" onClick={() => select('followup')}/>}
      {open && lane === 'work' && submitter && <IconButton icon="stop" title="Stop" label="Stop" onClick={() => select('stop')}/>}
      {onCheck && canAskCheck(thread) && <IconButton icon="checkCircle" title="Ask Factory to check this" label={asking === thread.id ? 'Asking…' : 'Ask Factory to check this'} aria-disabled={asking !== null} onClick={() => onCheck(thread.id)}/>}
      <IconButton icon="assign" title="Set owner" label="Set owner" onClick={() => select('owner')}/>
      <IconButton icon="digest" title="Set due date" label="Set due date" onClick={() => select('due')}/>
    </div>}
    <div className="ticket-label">
      <span className="ticket-progress" data-live={live}>
        <span className={'ticket-state ' + badge} title={!teammate && thread.failure_reason || threadWords(thread)}><Icon name={icon}/>{status}</span>
        {agentLabel && (lane === 'work' || lane === 'finished' || answer) && <AgentChip name={agentLabel}/>}
        {owner && <span className="ticket-owner" role="img" title={ownerLabel} aria-label={ownerLabel}><Face name={owner}/></span>}
        {!teammate && thread.delivery && <span role="img" className="ticket-delivery" aria-label={thread.delivery === 'folder' ? 'Saved in your projects folder' : 'Ready to download'}><Icon name={thread.delivery === 'folder' ? 'folder' : 'download'}/></span>}
      </span>
      <time className="ticket-when" dateTime={thread.updated_at} title={updated.toLocaleString()}>{updatedAgo(updated)}</time>
    </div>
    {(showProject && thread.project || thread.due_date) && <div className="ticket-people">
      {showProject && thread.project && <span><Icon name="folder"/>{repositoryLabel(thread.project, folders)}</span>}
      <DueLine due={thread.due_date} done={thread.status === 'done'} />
    </div>}
    {error && <p className="draft-error" role="alert">{error}</p>}
  </article>;
}

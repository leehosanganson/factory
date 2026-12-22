import { memo, useContext, useEffect, useRef, useState, type ComponentProps, type Ref } from 'react';
import { useChangeRequest } from './change-request';
import { FolderProjectsContext, repositoryLabel } from './repository-field';
import { Icon, IconButton, IconLink, type IconName } from './icons';
import { DueLine, dueWords } from './thread-due-date';
import { requestStatus, StatusChip, type StatusKey } from './status';
import { UndoChip, useCardTakeBack } from './actions';
import { ThreadAssigneePicker, assignedAgentLabel, reviewerNote, type ThreadAssign } from './assignee-picker';
import { faceInitials } from './face-initials';
import { CardLabels, CardPriority } from './ticket-marks';
import { useCardFit } from './card-fit';
import { useClockWords } from './card-clock';

// Priority is a ticket's urgency; a ticket without one leaves the field out.
export type Priority = 'urgent' | 'high' | 'medium' | 'low';

// priority, labels and position come from servers with a movable board; position orders a lane, highest first.
// mine is false for a teammate's request in the project listing; those rows are read-only and carry the project alias.
// question is the one-line preview of what the agent asked, sent only to the submitter while the request waits.
// task is a ticket's own text; agent is the assigned agent's name, or '' when none is.
export type Thread = { id: string; title?: string; task?: string; status: string; outcome?: 'failed' | 'stopped'; failure_reason?: string; question?: string; agent?: string; assigned_agent?: string; stopping?: boolean; queued?: boolean; waiting?: string; check?: string; check_count?: number; created_at: string; updated_at: string; completed_at?: string; mine?: boolean; project?: string; pull_request?: { url: string; number: number }; delivery?: 'folder' | 'download'; owner?: string; owner_name?: string; owner_mine?: boolean; due_date?: string; priority?: Priority; labels?: string[]; position?: number };

// threadLabel is the card text: the owner-visible title, a ticket's task, or the day the request was made when neither is visible.
export function threadLabel(thread: Pick<Thread, 'title' | 'task' | 'created_at'>) {
  return thread.title || thread.task?.trim().split('\n')[0] || `Request from ${new Date(thread.created_at).toLocaleString()}`;
}

const passedCheck = 'passed';
const checkWarned = (thread: Pick<Thread, 'status' | 'check'>) => thread.status === 'done' && !!thread.check && thread.check !== passedCheck;
// checkMark is a finished request's check result as one small icon with its words as the accessible name. It is not a status.
function checkMark(thread: Pick<Thread, 'status' | 'check' | 'check_count'>) {
  if (thread.status !== 'done' || !thread.check) return null;
  if (thread.check === passedCheck) {
    const count = thread.check_count;
    return { icon: 'checkCircle', tone: 'passed', words: !count ? 'Checks passed' : count === 1 ? '1 check passed' : `All ${count} checks passed` } as const;
  }
  if (thread.check === 'check_failed') return { icon: 'failed', tone: 'failed', words: 'A check failed' } as const;
  if (thread.check === 'not_checked') return { icon: 'clock', tone: 'unchecked', words: 'Not checked' } as const;
  return null;
}
// canAskCheck matches the request page's check button: the owner's own open request whose finished work was not checked or did not pass.
const canAskCheck = (thread: Thread) => checkWarned(thread) && thread.mine !== false && !thread.completed_at;

export type CardAction = 'answer' | 'followup' | 'stop' | 'due';
export type SelectCard = (id: string, action?: CardAction) => void;

// BoardLane is where a request sits on the board: Todo or one of the three lanes, the Failed group above them, or the
// Done and Stopped rows below them.
export type BoardLane = 'failed' | 'todo' | 'attention' | 'finished' | 'work' | 'done' | 'stopped';

// A failed request needs its owner until they close it; a teammate cannot act on it, so it sits in Done for them.
// An unknown server code waits as Queued, so it sits with Working.
export function threadLane(thread: Pick<Thread, 'status' | 'outcome' | 'completed_at' | 'mine'>): BoardLane {
  if (thread.outcome === 'failed') return thread.completed_at || thread.mine === false ? 'done' : 'failed';
  if (thread.outcome === 'stopped') return 'stopped';
  switch (thread.status) {
    case 'needs_answer':
    case 'need_attention': return 'attention';
    case 'done': return thread.completed_at ? 'done' : 'finished';
    case 'todo': return thread.completed_at ? 'done' : 'todo';
    default: return 'work';
  }
}

// cardReason is the one short line under a card that says why it is in its lane, from the list row alone: why a request
// needs you, or why its run failed. The list carries the question only for the person who can answer it; without it the
// question is named but not quoted. Only the owner sees a failure reason.
export function cardReason(thread: Pick<Thread, 'status' | 'outcome' | 'completed_at' | 'mine' | 'failure_reason' | 'question' | 'waiting'>) {
  const teammate = thread.mine === false;
  switch (threadLane(thread)) {
    case 'failed': return teammate ? undefined : thread.failure_reason?.trim() || undefined;
    case 'attention':
      if (thread.status === 'needs_answer') return teammate ? 'Waiting for an answer' : thread.question?.trim() || 'The agent asked you a question';
      return 'Factory lost track of this run, so it did not finish';
    // The server says this only when no agent can take the queued work now.
    case 'work': return thread.waiting;
    default: return undefined;
  }
}

export function updatedAgo(date: Date) {
  const minutes = Math.floor((Date.now() - date.getTime()) / 60000);
  if (minutes < 1) return 'Just now';
  if (minutes < 60) return minutes + 'm ago';
  if (minutes < 1440) return Math.floor(minutes / 60) + 'h ago';
  return Math.floor(minutes / 1440) + 'd ago';
}

// Any agent is no one agent in particular, so its face is the assign icon rather than letters.
export function Face({ name, agent = false }: { name: string; agent?: boolean }) {
  return <span className={agent ? 'ticket-face agent-face' : 'ticket-face'} aria-hidden="true">{agent && name === 'Any agent' ? <Icon name="assign"/> : faceInitials(name)}</span>;
}

// note adds to the chip's name and tooltip, such as who reviews the agent's work.
export function AgentChip({ name, avatarOnly = false, note }: { name: string; avatarOnly?: boolean; note?: string }) {
  const named = note ? `${name}, ${note}` : name;
  return <span className="ticket-agent" role="img" aria-label={named} title={note ? named : undefined}>
    <Face name={name} agent/>
    {!avatarOnly && <span className="agent-name">{name}</span>}
  </span>;
}

// CardTool is one action on a card: a button in its tools, or an item in its More menu.
export type CardTool = { icon: IconName; name: string; title?: string; href?: string; disabled?: boolean; run?: () => void };
export type CardToolOptions = { submitter: boolean; asking: string | null; sending: boolean; onSelect: SelectCard; onCheck?: (id: string) => void };

// useCardTools lists what the person can do to a request from the board.
export function useCardTools(thread: Thread, { submitter, asking, sending, onSelect, onCheck }: CardToolOptions): CardTool[] {
  const cr = useChangeRequest();
  // Work an assignment just started is stopped from the Stop chip on this card, so the tools leave out their own Stop.
  const stopChip = !!useCardTakeBack(`thread:${thread.id}`);
  const teammate = thread.mine === false;
  if (teammate && !thread.owner_mine) return [];
  const open = !teammate && !thread.completed_at && !thread.stopping;
  const answer = thread.status === 'needs_answer';
  const running = thread.status === 'in_progress' && !thread.outcome;
  const pr = !teammate && thread.pull_request;
  const tools: (CardTool | false | undefined)[] = [
    pr && pr.url.startsWith('https://') && { icon: 'external', name: cr.label(pr.number), title: cr.open(pr.number), href: pr.url },
    open && answer && submitter && { icon: 'reply', name: 'Answer', run: () => onSelect(thread.id, 'answer') },
    open && !answer && thread.status !== 'todo' && { icon: 'reply', name: 'Send back', run: () => onSelect(thread.id, 'followup') },
    open && running && submitter && !stopChip && { icon: 'stop', name: 'Stop', run: () => onSelect(thread.id, 'stop') },
    onCheck && canAskCheck(thread) && { icon: 'checkCircle', name: asking === thread.id ? 'Asking…' : 'Ask Factory to check this', title: 'Ask Factory to check this', disabled: sending, run: () => { if (!sending) onCheck(thread.id); } },
    { icon: 'digest', name: 'Set due date', run: () => onSelect(thread.id, 'due') },
  ];
  return tools.filter((tool): tool is CardTool => !!tool);
}

// TitleWords keeps each word of a card's title in one piece, so a title cut after two lines ends with a whole word. A
// very long word still breaks, because it may not fit on a line at all.
const longestWhole = 14;
function TitleWords({ text }: { text: string }) {
  return text.split(/(\s+)/).map((part, index) => index % 2 || part.length > longestWhole ? part : <span className="title-word" key={index}>{part}</span>);
}

// laneStatus is the status the card's lane already names; the card then leaves out the same chip, so status is said once.
// onRestart sends a stopped request's latest task again, as the request page's Start again does; restarting names the
// card whose restart is being sent.
function Card({ thread, selected, registerTicket, onSelect, onCheck, asking, onRestart, restarting = null, error, agentLabel, showProject, submitter, assign, laneStatus, onMenu, menuTools = false, canMark = false, menuOpen = false, shift, moving = false }: {
  thread: Thread; selected: boolean; registerTicket: Ref<HTMLButtonElement>; onSelect: SelectCard;
  onCheck?: (id: string) => void; asking: string | null; onRestart?: (id: string) => void; restarting?: string | null;
  error?: string; agentLabel?: string; showProject: boolean; submitter: boolean;
  assign?: ThreadAssign; laneStatus?: StatusKey;
  // onMenu opens the card's More menu. menuTools keeps every tool in that menu, so a narrow card shows one button that
  // has its own place. canMark is true when the person may set the priority, labels and place.
  onMenu: (id: string) => void; menuTools?: boolean; canMark?: boolean; menuOpen?: boolean;
  // moving is true for the card being dragged, which marks the place it would land; shift moves a card to make that place.
  moving?: boolean; shift?: { x: number; y: number };
}) {
  const folders = useContext(FolderProjectsContext);
  const teammate = thread.mine === false;
  const owner = thread.owner && (thread.owner_name || thread.owner);
  const ownerLabel = owner + (thread.owner_mine ? ' (you)' : '');
  const updated = new Date(thread.updated_at);
  const ago = useClockWords(() => updatedAgo(updated));
  // The due line words itself from today's date, so the card draws again when those words change.
  useClockWords(() => dueWords(thread.due_date, thread.status === 'done')?.text ?? '');
  const lane = threadLane(thread);
  // Only a running request is live or can be stopped; an unknown code shares the Working lane but waits as Queued.
  const running = thread.status === 'in_progress' && !thread.outcome;
  const live = running && !thread.queued && !thread.stopping;
  const check = checkMark(thread);
  const status = requestStatus(thread);
  const open = !teammate && !thread.completed_at && !thread.stopping;
  const answer = thread.status === 'needs_answer';
  // The submitter, the owner or an operator may pick the assignee of an open request; everyone else sees it.
  const canAssign = !!assign && (!teammate || !!thread.owner_mine) && !thread.completed_at;
  // A card shows the agent's tile when an agent is set, otherwise the person's initials. A run's agent shows while it
  // works or waits, even when the request names none.
  const runAgent = !thread.assigned_agent && agentLabel && (running || lane === 'finished' || answer) ? agentLabel : undefined;
  // The Failed and Needs you lanes already name the status, so the card says why in one short line; the request page has it all.
  const reason = cardReason(thread);
  // A quoted question names itself to screen readers, because its words alone may not say it waits for an answer.
  const quoted = answer && !teammate && !!thread.question?.trim();
  const sending = asking !== null || restarting !== null;
  const tools = useCardTools(thread, { submitter, asking, sending, onSelect: (id, action) => { setRevealed(false); onSelect(id, action); }, onCheck });
  // Start again is offered where the request page offers it: the owner's own stopped request that is still open.
  const canRestart = !!onRestart && lane === 'stopped' && open;
  const [revealed, setRevealed] = useState(false);
  const card = useRef<HTMLElement>(null);
  const start = useRef<{ id: number; x: number; y: number } | null>(null);
  const swiped = useRef(false);
  const project = showProject && thread.project ? repositoryLabel(thread.project, folders) : undefined;
  useCardFit(card, thread, project);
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
    className={`ticket request-card${selected ? ' is-selected' : ''}${teammate ? ' is-teammate' : ''}${moving ? ' is-moving' : ''}${menuOpen ? ' is-menu' : ''}`} data-revealed={revealed} style={shift && { translate: `${shift.x}px ${shift.y}px` }}
    onPointerDown={event => {
      swiped.current = false;
      // A mouse gets the tray on hover, so only touch and pen swipe.
      if (event.pointerType === 'mouse' || event.button !== 0 || (event.target as Element).closest('.card-tools, .undo-chip')) return;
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
    <button type="button" className="ticket-open thread-select" data-thread-id={thread.id} aria-pressed={selected} ref={registerTicket} onClick={() => select()}><span><TitleWords text={threadLabel(thread)}/></span></button>
    {tools.length > 0 && <div className="card-tools" role="group" aria-label="Request actions">
      {canRestart && <button type="button" className="row-restart" aria-disabled={sending} aria-label={restarting === thread.id ? `Restarting ${threadLabel(thread)}…` : `Restart ${threadLabel(thread)}`} onClick={() => { if (!sending) onRestart(thread.id); }}>{restarting === thread.id ? 'Restarting…' : 'Restart'}</button>}
      {!menuTools && tools.map(({ icon, name, title = name, href, disabled, run }) => href
        ? <IconLink key={icon} icon={icon} className="ticket-pr-link" label={name} title={title} href={href} target="_blank" rel="noreferrer noopener"/>
        : <IconButton key={icon} icon={icon} title={title} label={name} aria-disabled={disabled} onClick={run}/>)}
      {(menuTools || canMark) && <IconButton icon="more" title="More" label={menuTools && asking === thread.id ? 'Asking…' : 'More'} aria-haspopup="menu" aria-expanded={menuOpen} aria-disabled={menuTools && asking === thread.id ? true : undefined}
        onClick={() => { if (menuTools && asking === thread.id) return; setRevealed(false); onMenu(thread.id); }}/>}
    </div>}
    <div className="ticket-label">
      <span className="ticket-progress" data-live={live}>
        {status.key !== laneStatus && <StatusChip status={status} className="ticket-state" title={!teammate && thread.failure_reason || undefined}/>}
        {check && <span className="ticket-check" data-check={check.tone} role="img" aria-label={check.words} title={check.words}><Icon name={check.icon}/></span>}
        {runAgent && <AgentChip name={runAgent}/>}
        {canAssign ? <ThreadAssigneePicker id={`assignee-${thread.id}`} compact thread={thread} assign={assign}/>
          : thread.assigned_agent ? <AgentChip name={assignedAgentLabel(assign?.agents, thread) ?? thread.assigned_agent} avatarOnly note={reviewerNote(thread)}/>
            : owner && <span className="ticket-owner" role="img" title={ownerLabel} aria-label={ownerLabel}><Face name={owner}/></span>}
        {!teammate && thread.delivery && <span role="img" className="ticket-delivery" aria-label={thread.delivery === 'folder' ? 'Saved in your projects folder' : 'Ready to download'}><Icon name={thread.delivery === 'folder' ? 'folder' : 'download'}/></span>}
      </span>
      {/* The mark follows the face, so faces line up whether or not a card has a priority. */}
      <CardPriority value={thread.priority}/>
      {project && <span className="ticket-project">{project}</span>}
      <CardLabels labels={thread.labels}/>
      <DueLine due={thread.due_date} done={thread.status === 'done'} />
      {/* After its toast ends, the latest owner or due date change on this card can still be undone here. */}
      <UndoChip target={`thread:${thread.id}`}/>
      {/* The row never wraps: card-fit.ts leaves out whole items that do not fit. */}
      <time className="ticket-when" dateTime={thread.updated_at} title={`${ago}, ${updated.toLocaleString()}`}>{ago}</time>
    </div>
    {reason && <p className="ticket-reason" title={reason}>{quoted && <span className="visually-hidden">Question for you: </span>}{reason}</p>}
    {/* Answering is the one thing this card waits for, so on a computer it is always in view. */}
    {menuTools && open && answer && submitter && <button type="button" className="secondary card-answer" aria-label={`Answer: ${threadLabel(thread)}`} onClick={() => select('answer')}>Answer</button>}
    {error && <p className="draft-error" data-message="error">{error}</p>}
  </article>;
}

// A refresh of the list makes new objects with the same content, and only a card whose content changed draws again.
const sameContent = (a: unknown, b: unknown) => Object.is(a, b) || JSON.stringify(a) === JSON.stringify(b);
type CardProps = ComponentProps<typeof Card>;
function sameCard(before: CardProps, after: CardProps) {
  const names = new Set([...Object.keys(before), ...Object.keys(after)]) as Set<keyof CardProps>;
  return [...names].every((name) => name === 'thread' || name === 'shift' ? sameContent(before[name], after[name]) : Object.is(before[name], after[name]));
}
export const ThreadCard = memo(Card, sameCard);

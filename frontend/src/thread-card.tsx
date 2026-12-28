import { memo, useContext, useEffect, useRef, useState, type ComponentProps, type Ref } from 'react';
import { userHref } from './route';
import { useChangeRequest } from './change-request';
import { Icon, IconButton, IconLink, type IconName } from './icons';
import { DueLine, dueDayWords, dueWords } from './thread-due-date';
import { answerPending, requestStatus, StatusChip, type StatusKey } from './status';
import { UndoChip, useCardTakeBack } from './actions';
import { ThreadAssigneePicker, assignedAgentLabel, reviewerNote, type ThreadAssign } from './assignee-picker';
import { AgentNames, Face } from './face';
import { CardLabels, CardPriority } from './ticket-marks';
import { ProjectPictureMark } from './project-pictures';
import { useCardFit } from './card-fit';
import { useClockWords } from './card-clock';
import { plainInline } from './markdown';
import { DeliveryAction, deliveryWords, offline, OfflineDownload, type Delivery } from './work-copy';
import { CardApproval, CardReply } from './card-decision';
import { personTurn, TurnFace } from './turn';

// Priority is a ticket's urgency; a ticket without one leaves the field out.
export type Priority = 'urgent' | 'high' | 'medium' | 'low';

// priority, labels and position come from servers with a movable board; position orders a lane, highest first.
// mine is false for someone else's request in the project listing; those rows are read-only and carry the project alias.
// question is the one-line preview of what the agent asked, sent only to the submitter while the request waits.
// run_agent is the latest run's public label; assigned_agent is a saved choice.
export type Thread = { id: string; asset_id?: string; title?: string; task?: string; state?: string; status: string; via?: string; via_for?: string; outcome?: 'failed' | 'stopped'; failure?: string; failure_reason?: string; question?: string; agent?: string; run_agent?: string; assigned_agent?: string; stopping?: boolean; can_stop?: boolean; queued?: boolean; waiting?: string; check?: string; check_count?: number; created_at: string; updated_at: string; completed_at?: string; mine?: boolean; project?: string; pull_request?: { url: string; number: number }; delivery?: 'folder' | 'download' | Delivery; owner?: string; owner_name?: string; owner_mine?: boolean; start_date?: string; due_date?: string; priority?: Priority; labels?: string[]; position?: number };

// threadLabel is the card text: the owner-visible title, a ticket's task, or the day the request was made when neither is visible.
export function threadLabel(thread: Pick<Thread, 'title' | 'task' | 'created_at'>) {
  return thread.title || thread.task?.trim().split('\n')[0] || `Ticket from ${new Date(thread.created_at).toLocaleString()}`;
}

const passedCheck = 'passed';
function checkMark(thread: Thread, key: StatusKey) {
  if ((key !== 'review' && key !== 'done') || !thread.check) return null;
  if (thread.check === passedCheck) {
    const count = thread.check_count;
    return { icon: 'checkCircle', tone: 'passed', words: !count ? 'Checks passed' : count === 1 ? '1 check passed' : `All ${count} checks passed` } as const;
  }
  if (thread.check === 'check_failed') return { icon: 'failed', tone: 'failed', words: 'A check failed' } as const;
  if (thread.check === 'not_checked') return { icon: 'clock', tone: 'unchecked', words: 'Not checked' } as const;
  return null;
}
// A change saved in the projects folder is not checked again: a run that only tests it saves no new change, so the request
// would lose the one that Approve applies.
const canAskCheck = (thread: Thread) => thread.delivery !== 'folder' && requestStatus(thread).key === 'review' && thread.mine !== false && !!thread.check && thread.check !== passedCheck;

export type CardAction = 'answer' | 'followup' | 'stop' | 'due';
export type SelectCard = (id: string, action?: CardAction) => void;

// BoardLane is where a request sits on the board: Todo or one of the three lanes, the Failed group above them, or the
// Done and Stopped rows below them.
export type BoardLane = 'failed' | 'todo' | 'attention' | 'finished' | 'work' | 'done' | 'stopped';

const lanes: Record<StatusKey, BoardLane> = {
  todo: 'todo', needs_you: 'attention', review: 'finished', working: 'work', queued: 'work', failed: 'failed', stopped: 'stopped', done: 'done',
};

export function threadLane(thread: Thread): BoardLane {
  const key = requestStatus(thread).key;
  return key === 'failed' && thread.mine === false ? 'done' : lanes[key];
}

// cardReason is the one short line on a card or an Inbox row that says why it is in its lane, from the list row alone: why a request
// needs you, or why its run failed. The list carries the question only for the person who can answer it; without it the
// question is named but not quoted. Only fixed, coded reasons can be shared with others.
export function cardReason(thread: Thread) {
  if (thread.delivery && typeof thread.delivery === 'object') return deliveryWords(thread.delivery);
  const teammate = thread.mine === false;
  if (requestStatus(thread).key === 'failed' && (!teammate || thread.failure)) return thread.failure_reason?.trim() || undefined;
  switch (threadLane(thread)) {
    case 'attention':
      if (answerPending(thread)) return teammate ? 'Waiting for an answer' : thread.question?.trim() || 'The agent asked you a question';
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

// AgoWords shows only the number and unit of a time such as "2d ago"; a screen reader still reads the whole.
function AgoWords({ text }: { text: string }) {
  const short = text.replace(/ ago$/, '');
  return <>{short}{short !== text && <span className="visually-hidden"> ago</span>}</>;
}

// note adds to the chip's name and tooltip, such as who reviews the agent's work.
export function AgentChip({ name, id, link = false, avatarOnly = false, note }: { name: string; id?: string; link?: boolean; avatarOnly?: boolean; note?: string }) {
  const names = useContext(AgentNames);
  // Read-only tickets carry a public label instead of the agent ID.
  const target = link && (id || [...names].find(([, label]) => label === name)?.[0]);
  const named = note ? `${name}, ${note}` : name;
  const chip = <span className="ticket-agent" role="img" aria-label={named} title={named}>
    <Face name={name} agent captioned/>
    {!avatarOnly && <span className="agent-name">{name}</span>}
  </span>;
  return target && target !== 'automatic' ? <a className="assignee-link" href={userHref('agent', target)}>{chip}</a> : chip;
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
  const { key } = requestStatus(thread);
  const open = !teammate && key !== 'done' && !thread.stopping;
  const answer = answerPending(thread);
  const running = key === 'working' || key === 'queued';
  const pr = !teammate && thread.pull_request;
  const tools: (CardTool | false | undefined)[] = [
    pr && pr.url.startsWith('https://') && { icon: 'external', name: cr.label(pr.number), title: cr.open(pr.number), href: pr.url },
    open && answer && submitter && { icon: 'reply', name: 'Answer', run: () => onSelect(thread.id, 'answer') },
    open && !answer && key !== 'todo' && { icon: 'reply', name: 'Send back', run: () => onSelect(thread.id, 'followup') },
    open && running && thread.can_stop && !stopChip && { icon: 'stop', name: 'Stop', run: () => onSelect(thread.id, 'stop') },
    onCheck && canAskCheck(thread) && { icon: 'checkCircle', name: asking === thread.id ? 'Sending…' : 'Check this work', title: 'Check this work', disabled: sending, run: () => { if (!sending) onCheck(thread.id); } },
    { icon: 'digest', name: 'Set due date', run: () => onSelect(thread.id, 'due') },
  ];
  return tools.filter((tool): tool is CardTool => !!tool);
}

function cardTitle(title: string) {
  return title.includes('](') ? plainInline(title).trim() || title : title;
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
function Card({ thread, refresh, selected, registerTicket, onSelect, onCheck, asking, onRestart, restarting = null, error, agentLabel, project, projectID, picture, submitter, assign, laneStatus, onMenu, menuTools = false, canMark = false, menuOpen = false, shift, moving = false }: {
  thread: Thread; refresh: () => Promise<boolean>; selected: boolean; registerTicket: Ref<HTMLButtonElement>; onSelect: SelectCard;
  onCheck?: (id: string) => void; asking: string | null; onRestart?: (id: string) => void; restarting?: string | null;
  error?: string; agentLabel?: string; project?: string; projectID?: string; picture?: string; submitter: boolean;
  assign?: ThreadAssign; laneStatus?: StatusKey;
  // onMenu opens the card's More menu. menuTools keeps every tool in that menu, so a narrow card shows one button that
  // has its own place. canMark is true when the person may set the priority, labels and place.
  onMenu: (id: string) => void; menuTools?: boolean; canMark?: boolean; menuOpen?: boolean;
  // moving is true for the card being dragged, which marks the place it would land; shift moves a card to make that place.
  moving?: boolean; shift?: { x: number; y: number };
}) {
  const teammate = thread.mine === false;
  const owner = thread.owner && (thread.owner_name || thread.owner);
  const ownerLabel = owner + (thread.owner_mine ? ' (you)' : '');
  const updated = new Date(thread.updated_at);
  const ago = useClockWords(() => updatedAgo(updated));
  // The due line words itself from today's date, so the card draws again when those words change.
  const status = requestStatus(thread);
  useClockWords(() => dueWords(thread.due_date, status.key === 'done')?.text ?? '');
  const due = dueWords(thread.due_date, status.key === 'done');
  // Once the request is late or done, only the due day matters, so the start leaves the card.
  const showStart = !!thread.start_date && thread.start_date !== thread.due_date && !due?.overdue && status.key !== 'done';
  // A range within one month names the month once, at its end: 26 – 28 Dec.
  const startDate = thread.start_date && dueDayWords(thread.start_date, false, false);
  const sameMonth = !!startDate && thread.start_date?.slice(0, 7) === thread.due_date?.slice(0, 7) && !!due && !due.text.endsWith('today') && /^\d/.test(startDate);
  const lane = threadLane(thread);
  const live = status.key === 'working';
  const running = live || status.key === 'queued';
  const check = checkMark(thread, status.key);
  const open = !teammate && status.key !== 'done' && !thread.stopping;
  const answer = answerPending(thread);
  // The submitter, the owner or an operator may pick the assignee of an open request; everyone else sees it.
  const canAssign = !!assign && (!teammate || !!thread.owner_mine) && status.key !== 'done';
  const runAgent = !thread.assigned_agent && (!thread.owner || running) ? agentLabel : undefined;
  // The assignee's face carries the turn when it is that person's; otherwise their face follows the agent's.
  const turn = personTurn(thread);
  const [replying, setReplying] = useState(false);
  const ownerTurn = turn?.owner && !thread.assigned_agent && !runAgent ? turn : undefined;
  const turnNote = ownerTurn && `waiting for ${ownerTurn.mine ? 'you' : 'them'}`;
  const ownerWords = turnNote ? `${ownerLabel}, ${turnNote}` : ownerLabel;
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
  useCardFit(card, thread);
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
    const bounds = card.current?.getBoundingClientRect();
    if (bounds) {
      document.documentElement.style.setProperty('--card-x', (bounds.left + bounds.width / 2) + 'px');
      document.documentElement.style.setProperty('--card-y', (bounds.top + bounds.height / 2) + 'px');
    }
    onSelect(thread.id, action);
  }
  return <article ref={card} aria-label={teammate ? "Someone else's ticket" : undefined}
    className={`ticket request-card${selected ? ' is-selected' : ''}${teammate ? ' is-teammate' : ''}${moving ? ' is-moving' : ''}${menuOpen ? ' is-menu' : ''}`} data-revealed={revealed} style={shift && { translate: `${shift.x}px ${shift.y}px` }}
    onPointerDown={event => {
      swiped.current = false;
      // A mouse gets the tray on hover, so only touch and pen swipe.
      if (event.pointerType === 'mouse' || event.button !== 0 || (event.target as Element).closest('.card-tools, .undo-chip, .card-answer, .card-reply, .card-approve, .copy-card-action, .assignee-picker')) return;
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
    <button type="button" className="ticket-open thread-select" data-thread-id={thread.id} aria-pressed={selected} ref={registerTicket} onClick={() => select()}><span><TitleWords text={cardTitle(threadLabel(thread))}/></span></button>
    {tools.length > 0 && <div className="card-tools" role="group" aria-label="Ticket actions">
      {canRestart && <button type="button" className="row-restart" aria-disabled={sending} aria-label={restarting === thread.id ? `Restarting ${threadLabel(thread)}…` : `Restart ${threadLabel(thread)}`} onClick={() => { if (!sending) onRestart(thread.id); }}>{restarting === thread.id ? 'Restarting…' : 'Restart'}</button>}
      {!menuTools && tools.filter(({ name }) => name !== 'Answer').map(({ icon, name, title = name, href, disabled, run }) => href
        ? <IconLink key={icon} icon={icon} className="ticket-pr-link" label={name} title={title} href={href} target="_blank" rel="noreferrer noopener"/>
        : <IconButton key={icon} icon={icon} title={title} label={name} aria-disabled={disabled} onClick={run}/>)}
      {(menuTools || canMark) && <IconButton icon="more" title="More" label={menuTools && asking === thread.id ? 'Sending…' : 'More'} aria-haspopup="menu" aria-expanded={menuOpen} aria-disabled={menuTools && asking === thread.id ? true : undefined}
        onClick={() => { if (menuTools && asking === thread.id) return; setRevealed(false); onMenu(thread.id); }}/>}
    </div>}
    {reason && <p className="ticket-reason" title={reason}>{quoted && <span className="visually-hidden">Question for you: </span>}{reason}</p>}
    <div className="ticket-label">
      {project && <div className="card-place">{projectID && <ProjectPictureMark mark={{ id: projectID, name: project, picture: picture ?? '' }}/>}<span className="ticket-project">{project}</span></div>}
      <span className="ticket-progress" data-live={live} data-turn={ownerTurn?.tone} data-mine={ownerTurn?.mine || undefined}>
        {status.key !== laneStatus && <StatusChip status={status} className="ticket-state" title={!teammate && thread.failure_reason || undefined}/>}
        {check && <span className="ticket-check" data-check={check.tone} role="img" aria-label={check.words} title={check.words}><Icon name={check.icon}/></span>}
        {!canAssign && runAgent && <AgentChip link name={runAgent} id={teammate ? undefined : thread.agent}/>}
        {canAssign ? <ThreadAssigneePicker id={`assignee-${thread.id}`} compact thread={thread} assign={assign} runAgent={runAgent} turnNote={turnNote}/>
          : thread.assigned_agent ? <AgentChip link id={teammate ? undefined : thread.assigned_agent} name={assignedAgentLabel(assign?.agents, thread) ?? thread.assigned_agent} avatarOnly note={reviewerNote(thread)}/>
            : owner && <a className="ticket-owner assignee-link" href={userHref('person', thread.owner!)} title={ownerWords} aria-label={ownerWords}><Face name={owner} captioned/></a>}
        {turn && !ownerTurn && <TurnFace turn={turn}/>}
        {!teammate && typeof thread.delivery === 'string' && <span role="img" className="ticket-delivery" aria-label={thread.delivery === 'folder' ? 'Changes saved on your Factory server' : 'Ready to download'}><Icon name={thread.delivery === 'folder' ? 'folder' : 'download'}/></span>}
      </span>
      <CardPriority value={thread.priority}/>

      <CardLabels labels={thread.labels}/>
      {showStart && <span className="ticket-start">
        <Icon name="digest"/><time dateTime={thread.start_date}><span className={thread.due_date ? 'visually-hidden' : undefined}>From </span>{sameMonth ? <>{parseInt(startDate)}<span className="visually-hidden">{startDate.replace(/^\d+/, '')}</span></> : startDate}</time>
        {thread.due_date && <span aria-hidden="true">–</span>}
      </span>}
      <DueLine mark due={thread.due_date} done={status.key === 'done'} />
      {/* After its toast ends, the latest owner or due date change on this card can still be undone here. */}
      <UndoChip target={`thread:${thread.id}`} allowStop={running}/>
      {/* The row never wraps: card-fit.ts leaves out whole items that do not fit. */}
      <time className="ticket-when" dateTime={thread.updated_at} title={`${ago}, ${updated.toLocaleString()}`}><AgoWords text={ago}/></time>
      {/* Answering is the one thing this card waits for, so the button is always in view and the tray does not repeat it. */}
      {open && answer && submitter && <button type="button" className="card-answer" aria-label={`Answer: ${threadLabel(thread)}`} aria-expanded={quoted ? replying : undefined} onClick={() => quoted && assign ? setReplying(!replying) : select('answer')}>Answer</button>}
      {open && submitter && assign && status.key === 'review' && <CardApproval thread={thread} csrf={assign.csrf} refresh={refresh}/>}
    </div>
    {assign && thread.delivery && typeof thread.delivery === 'object' && (thread.delivery.state === 'refused' && offline(thread.delivery)
      ? <OfflineDownload key={thread.delivery.job_id} threadID={thread.id} jobID={thread.delivery.job_id}/>
      : <DeliveryAction card delivery={thread.delivery} csrf={assign.csrf} refresh={refresh}/> )}
    {replying && open && quoted && submitter && assign && <CardReply key={thread.question} thread={thread} csrf={assign.csrf} refresh={refresh} close={() => {
      setReplying(false);
      card.current?.querySelector<HTMLButtonElement>('.card-answer')?.focus();
    }}/>}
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

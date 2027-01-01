import { memo, useContext, useEffect, useRef, useState, type ComponentProps, type Ref } from 'react';
import { updatedAgo } from './dates';
import { Updated } from './updated';
import { wideLayout } from './layout';
import { userHref } from './route';
import { useChangeRequest } from './change-request';
import { Icon, IconButton, IconLink, type IconName } from './icons';
import { dueDayWords, dueWords } from './due-dates';
import { DueLine } from './thread-due-date';
import { answerPending, personWorking, requestStatus, StatusChip, type StatusKey } from './status';
import { UndoChip, useCardTakeBack, useUndoInToast } from './actions';
import { ThreadAssigneePicker, assignedAgentLabel, type ThreadAssign } from './assignee-picker';
import { AgentNames, Face } from './face';
import { CardLabels, CardPriority } from './ticket-marks';
import { ProjectPictureMark } from './project-pictures';
import { threadLane, type Priority } from './board-order';
import { useCardFit } from './card-fit';
import { LiveStep, type AgentStep } from './live-step';
import { useClockWords } from './card-clock';
import { plainInline } from './markdown';
import { deliveryWords, type Delivery } from './work-copy';
import { personTurn, TurnFace } from './turn';
import { caught, glide, Tracker } from './motion';

// priority, labels and position come from servers with a movable board; position orders a lane, highest first.
// mine is false for someone else's request in the project listing; those rows are read-only and carry the project alias.
// question is the one-line preview of what the agent asked, sent only to the submitter while the request waits.
// run_agent is the latest run's public label; assigned_agent is a saved choice.
export type Thread = { github_check_state?: string; github_check_reason?: 'closed'; github_failed?: string[]; correction?: number; github_number?: number; github_issue?: import('./github-issues').GitHubIssue; review?: { latest_id?: string; job_id?: string; paired?: boolean; send_back?: boolean; comment_back?: boolean; take_over?: boolean; restart?: boolean }; step_turn?: 'agent' | 'person' | 'nobody'; active_step?: string; owner_revision?: number; steps?: import('./ticket-steps').TicketStep[]; ticket_turn?: 'build' | 'check' | 'fix' | 'recheck'; backlog?: boolean; id: string; criteria?: import('./ticket-criteria').Criterion[]; assets?: import('./ticket-assets').TicketAsset[]; step?: AgentStep; asset_id?: string; title?: string; task?: string; state?: string; started_at?: string; status: string; via?: string; via_for?: string; outcome?: 'failed' | 'stopped'; failure?: string; failure_reason?: string; question?: string; agent?: string; run_agent?: string; assigned_agent?: string; stopping?: boolean; can_stop?: boolean; queued?: boolean; waiting?: string; check?: string; check_count?: number; created_at: string; updated_at: string; updated_by?: string; completed_at?: string; mine?: boolean; project?: string; pull_request?: { url: string; number: number }; delivery?: 'folder' | 'download' | Delivery; owner?: string; owner_name?: string; owner_mine?: boolean; start_date?: string; due_date?: string; priority?: Priority; labels?: string[]; position?: number };

// threadLabel is the card text: the owner-visible title, a ticket's task, or the day the request was made when neither is visible.
export function threadLabel(thread: Pick<Thread, 'title' | 'task' | 'created_at'>) {
  return thread.title || thread.task?.trim().split('\n')[0] || `Ticket from ${new Date(thread.created_at).toLocaleString()}`;
}

const passedCheck = 'passed';
// A change saved in the projects folder is not checked again: a run that only tests it saves no new change, so the request
// would lose the one that Approve applies.
const canAskCheck = (thread: Thread) => !thread.step_turn && thread.delivery !== 'folder' && requestStatus(thread).key === 'review' && thread.mine !== false && !!thread.check && thread.check !== passedCheck;

export type CardAction = 'answer' | 'followup' | 'stop' | 'due';
export type SelectCard = (id: string, action?: CardAction) => void;

// failedChecks names one failed GitHub check, or counts several.
const failedChecks = (names: string[]) => names.length === 1 ? names[0] : `${names.length} checks`;
// repairWords says what an automatic correction repairs. It is empty when none is under way.
export const repairWords = (thread: Thread) => thread.github_failed?.length && thread.correction && !thread.completed_at && !thread.stopping && threadLane(thread) === 'work'
  ? `Fixing ${failedChecks(thread.github_failed)} · Correction ${thread.correction}` : '';

// cardReason is the one short line on a card or an Inbox row that says why it is in its lane, from the list row alone: why a request
// needs you, or why its run failed. The list carries the question only for the person who can answer it; without it the
// question is named but not quoted. Only fixed, coded reasons can be shared with others.
export function cardReason(thread: Thread) {
  if (!thread.completed_at) {
    switch (thread.github_check_state) {
      case 'waiting': return 'Waiting for GitHub';
      case 'offline': return 'GitHub does not answer';
      case 'failed':
        if (thread.github_check_reason === 'closed') return 'Pull request closed';
        return `${thread.github_failed?.length ? failedChecks(thread.github_failed) : 'GitHub check'} failed`;
      case 'stale': return 'Check out of date';
    }
  }
  const repair = repairWords(thread);
  if (repair) return repair;
  if (thread.delivery && typeof thread.delivery === 'object') return deliveryWords(thread.delivery);
  const teammate = thread.mine === false;
  if (requestStatus(thread).key === 'failed' && (!teammate || thread.failure)) return thread.failure_reason?.trim() || undefined;
  if ((thread.ticket_turn || thread.step_turn === 'nobody') && !thread.completed_at && !thread.stopping) {
    if (requestStatus(thread).key === 'review') return thread.owner && !thread.owner_mine ? 'Waiting for approval' : 'You approve';
    if (thread.ticket_turn && threadLane(thread) === 'work' && !thread.queued && thread.run_agent) {
      const action = { build: 'building', check: 'checking', fix: 'fixing a fault', recheck: 'checking again' }[thread.ticket_turn];
      return `${thread.run_agent} is ${action}`;
    }
  }
  switch (threadLane(thread)) {
    case 'attention':
      if (answerPending(thread)) return teammate ? 'Waiting for an answer' : thread.question?.trim() || 'The agent asked you a question';
      return 'Factory lost track of this run, so it did not finish';
    // The server says this only when no agent can take the queued work now.
    case 'work': return personWorking(thread) ? undefined : thread.waiting;
    default: return undefined;
  }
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
  const running = (key === 'working' && !personWorking(thread)) || key === 'queued';
  const pr = !teammate && thread.pull_request;
  const tools: (CardTool | false | undefined)[] = [
    pr && pr.url.startsWith('https://') && { icon: 'external', name: cr.label(pr.number), title: cr.open(pr.number), href: pr.url },
    open && answer && submitter && { icon: 'reply', name: 'Answer', run: () => onSelect(thread.id, 'answer') },
    open && !answer && key !== 'todo' && !personWorking(thread) && { icon: 'reply', name: 'Send back', run: () => onSelect(thread.id, 'followup') },
    open && running && thread.can_stop && !stopChip && { icon: 'stop', name: 'Stop', run: () => onSelect(thread.id, 'stop') },
    onCheck && canAskCheck(thread) && { icon: 'checkCircle', name: asking === thread.id ? 'Sending…' : 'Check this work', title: 'Check this work', disabled: sending, run: () => { if (!sending) { if (thread.github_number) onSelect(thread.id); else onCheck(thread.id); } } },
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
function Card({ thread, row, selected, registerTicket, onSelect, onCheck, asking, error, agentLabel, project, projectID, picture, submitter, assign, laneStatus, onMenu, menuTools = false, canMark = false, menuOpen = false, shift, moving = false, landing = false }: {
  thread: Thread; row: boolean; selected: boolean; registerTicket: Ref<HTMLButtonElement>; onSelect: SelectCard;
  onCheck?: (id: string) => void; asking: string | null;
  error?: string; agentLabel?: string; project?: string; projectID?: string; picture?: string; submitter: boolean;
  assign?: ThreadAssign; laneStatus?: StatusKey;
  // onMenu opens the card's More menu. menuTools keeps every tool in that menu, so a narrow card shows one button that
  // has its own place. canMark is true when the person may set the priority, labels and place.
  onMenu: (id: string) => void; menuTools?: boolean; canMark?: boolean; menuOpen?: boolean;
  // moving is true for the card being dragged, which marks the place it would land; shift moves a card to make that place.
  // landing keeps the card unseen until the lifted one has settled on it.
  moving?: boolean; landing?: boolean; shift?: { x: number; y: number };
}) {
  const teammate = thread.mine === false;
  const owner = thread.owner && (thread.owner_name || thread.owner);
  const ownerLabel = owner + (thread.owner_mine ? ' (you)' : '');
  const updated = new Date(thread.updated_at);
  const ago = useClockWords(() => row ? updatedAgo(updated) : '');
  // The due line words itself from today's date, so the card draws again when those words change.
  const status = requestStatus(thread);
  useClockWords(() => dueWords(thread.due_date, status.key === 'done')?.text ?? '');
  const due = dueWords(thread.due_date, status.key === 'done');
  // Once the request is late or done, only the due day matters, so the start leaves the card.
  const showStart = !!thread.start_date && thread.start_date !== thread.due_date && !due?.overdue && status.key !== 'done';
  // A range within one month names the month once, at its end: 26 – 28 Dec.
  const startDate = thread.start_date && dueDayWords(thread.start_date, false, false);
  const sameMonth = !!startDate && thread.start_date?.slice(0, 7) === thread.due_date?.slice(0, 7) && !!due && !due.text.endsWith('today') && /^\d/.test(startDate);
  const live = status.key === 'working' && !personWorking(thread);
  const running = live || status.key === 'queued';
  const failedCheck = (status.key === 'review' || status.key === 'done') && thread.check === 'check_failed' || !!repairWords(thread);
  const answer = answerPending(thread);
  // The submitter, the owner or an operator may pick the assignee of an open request; everyone else sees it.
  const canAssign = !!assign && (!teammate || !!thread.owner_mine) && status.key !== 'done';
  const runAgent = !thread.assigned_agent ? agentLabel : undefined;
  // A ring belongs only to the person who must act. An agent's tooltip names that person instead.
  const turn = personTurn(thread);
  const ownerTurn = turn?.owner && !thread.assigned_agent && !runAgent ? turn : undefined;
  const turnNote = turn && `waiting for ${turn.mine ? 'you' : ownerTurn ? 'them' : turn.name ?? 'whoever sent it'}`;
  const reviewer = (thread.assigned_agent || runAgent) && owner ? `reviewer ${ownerLabel}` : undefined;
  const faceNote = [reviewer, turnNote].filter(Boolean).join(', ');
  const ownerWords = turnNote ? `${ownerLabel}, ${turnNote}` : ownerLabel;
  // The Failed and Needs you lanes already name the status, so the card says why in one short line; the request page has it all.
  const reason = cardReason(thread);
  // A quoted question names itself to screen readers, because its words alone may not say it waits for an answer.
  const quoted = answer && !teammate && !!thread.question?.trim();
  const sending = asking !== null;
  const tools = useCardTools(thread, { submitter, asking, sending, onSelect: (id, action) => { setRevealed(false); onSelect(id, action); }, onCheck });
  const [revealed, setRevealed] = useState(false);
  const card = useRef<HTMLElement>(null);
  const start = useRef<{ id: number; x: number; y: number; hand: Tracker; along?: boolean } | null>(null);
  const swiped = useRef(false);
  const undoInToast = useUndoInToast(`thread:${thread.id}`);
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

  // settle lets go of a swiped card: it goes back to its place with the speed of the finger.
  function settle(at: number) {
    const from = start.current;
    start.current = null;
    if (!from?.along) return;
    const { x } = caught(card.current!);
    card.current!.style.transform = '';
    glide(card.current!, { x, y: 0 }, { speed: from.hand.speed(at) });
  }
  function select(action?: CardAction) {
    setRevealed(false);
    const bounds = card.current?.getBoundingClientRect();
    if (bounds) {
      document.documentElement.style.setProperty('--card-x', (bounds.left + bounds.width / 2) + 'px');
      document.documentElement.style.setProperty('--card-y', (bounds.top + bounds.height / 2) + 'px');
    }
    onSelect(thread.id, action);
  }
  const checks = failedCheck && <span className="ticket-check" role="img" aria-label="A check failed" title="A check failed"><Icon name="failed"/></span>;
  const delivery = !teammate && typeof thread.delivery === 'string' && <span role="img" className="ticket-delivery" aria-label={thread.delivery === 'folder' ? 'Changes saved on your Factory server' : 'Ready to download'}><Icon name={thread.delivery === 'folder' ? 'folder' : 'download'}/></span>;
  return <article ref={card} aria-label={teammate ? "Someone else's ticket" : row ? undefined : status.word}
    className={`ticket request-card${selected ? ' is-selected' : ''}${teammate ? ' is-teammate' : ''}${moving ? ' is-moving' : ''}${landing ? ' is-landing' : ''}${menuOpen ? ' is-menu' : ''}`} data-revealed={revealed} style={shift && { translate: `${shift.x}px ${shift.y}px` }}
    onPointerDown={event => {
      swiped.current = false;
      // A mouse gets the tray on hover, so only touch and pen swipe.
      if (thread.backlog || event.currentTarget.closest('.ticket-lanes') && matchMedia(wideLayout).matches) return;
      if (event.pointerType === 'mouse' || event.button !== 0 || (event.target as Element).closest('.card-tools, .undo-chip, .assignee-picker')) return;
      start.current = { id: event.pointerId, x: event.clientX, y: event.clientY, hand: new Tracker() };
      const button = event.currentTarget.querySelector('button')!;
      try { button.setPointerCapture(event.pointerId); } catch { /* best-effort: throws when the pointer is no longer active */ }
    }}
    onPointerMove={event => {
      const from = start.current;
      if (!from || from.id !== event.pointerId) return;
      if (moving) {
        // The finger lifted the card (board-move.tsx), so it no longer swipes.
        start.current = null;
        return;
      }
      const dx = event.clientX - from.x;
      from.hand.add(event.clientX, 0, event.timeStamp);
      // A finger that goes up or down first scrolls the page, so the card stays.
      from.along ??= Math.hypot(dx, event.clientY - from.y) < 10 ? undefined : Math.abs(dx) > Math.abs(event.clientY - from.y);
      if (from.along) event.currentTarget.style.transform = `translateX(${dx}px)`;
    }}
    onPointerCancel={event => settle(event.timeStamp)}
    onPointerUp={event => {
      const from = start.current;
      if (!from || moving || from.id !== event.pointerId) return;
      const dx = event.clientX - from.x;
      settle(event.timeStamp);
      if (Math.abs(dx) < 60 || Math.abs(dx) <= Math.abs(event.clientY - from.y)) return;
      swiped.current = true;
      if (dx > 0) select();
      else setRevealed(true);
    }}
    onClickCapture={event => {
      // A touch swipe can still produce a click on the title or newly revealed tray.
      if (swiped.current && event.detail) { event.preventDefault(); event.stopPropagation(); }
    }}>
    <button type="button" className="ticket-open thread-select" data-thread-id={thread.id} aria-pressed={selected} ref={registerTicket} onClick={() => select()}><span>{thread.backlog ? threadLabel(thread) : <TitleWords text={cardTitle(threadLabel(thread))}/>}</span>{thread.github_number && <small className="issue-number muted">GitHub #{thread.github_number}</small>}</button>
    {!thread.backlog && tools.length > 0 && <div className="card-tools" role="group" aria-label="Ticket actions">
      {!menuTools && tools.filter(({ name }) => name !== 'Answer').map(({ icon, name, title = name, href, disabled, run }) => href
        ? <IconLink key={icon} icon={icon} className="ticket-pr-link" label={name} title={title} href={href} target="_blank" rel="noreferrer noopener"/>
        : <IconButton key={icon} icon={icon} title={title} label={name} aria-disabled={disabled} onClick={run}/>)}
      {(menuTools || canMark) && <IconButton icon="more" title="More" label={menuTools && asking === thread.id ? 'Sending…' : 'More'} aria-haspopup="menu" aria-expanded={menuOpen} aria-disabled={menuTools && asking === thread.id ? true : undefined}
        onClick={() => { if (menuTools && asking === thread.id) return; setRevealed(false); onMenu(thread.id); }}/>}
    </div>}
    {live && !reason && thread.step && <LiveStep step={thread.step}/>}
    {reason && <p className="ticket-reason" title={reason}>{quoted && <span className="visually-hidden">Question for you: </span>}{reason}</p>}
    <div className="ticket-label" data-undo-in-toast={undoInToast || undefined}>
      {project && <div className="card-place" role="img" aria-label={project} title={project}><ProjectPictureMark mark={{ id: projectID ?? project, name: project, picture: picture ?? '' }}/><span className="ticket-project">{project}</span></div>}
      <span className="ticket-progress" data-live={live} data-turn={ownerTurn?.tone} data-mine={ownerTurn?.mine || undefined}>
        {status.key !== laneStatus && <StatusChip status={status} className="ticket-state" title={!teammate && thread.failure_reason || undefined}/>}
        {row && checks}
        {canAssign ? <ThreadAssigneePicker id={`assignee-${thread.id}`} compact thread={thread} assign={thread.github_number ? { ...assign, reviewIssue: () => { select(); return false; } } : assign} runAgent={runAgent} turnNote={faceNote}/>
          : runAgent ? <AgentChip link name={runAgent} id={teammate ? undefined : thread.agent} avatarOnly note={faceNote}/>
          : thread.assigned_agent ? <AgentChip link id={teammate ? undefined : thread.assigned_agent} name={assignedAgentLabel(assign?.agents, thread) ?? thread.assigned_agent} avatarOnly note={faceNote}/>
            : owner ? <a className="ticket-owner assignee-link" href={userHref('person', thread.owner!)} title={ownerWords} aria-label={ownerWords}><Face name={owner} captioned/></a>
            : turn && <TurnFace turn={turn}/>}
        {row && delivery}
      </span>
      <CardPriority value={thread.priority}/>

      <CardLabels labels={thread.labels}/>
      {!row && delivery}
      {!row && checks}
      {showStart && <span className="ticket-start">
        <Icon name="digest"/><time dateTime={thread.start_date}><span className={thread.due_date ? 'visually-hidden' : undefined}>From </span>{sameMonth ? <>{parseInt(startDate)}<span className="visually-hidden">{startDate.replace(/^\d+/, '')}</span></> : startDate}</time>
        {thread.due_date && <span aria-hidden="true">–</span>}
      </span>}
      <DueLine mark due={thread.due_date} done={status.key === 'done'} />
      {/* After its toast ends, the latest owner or due date change on this card can still be undone here. */}
      <UndoChip target={`thread:${thread.id}`} allowStop={running}/>
      {/* The row never wraps: card-fit.ts leaves out whole items that do not fit. */}
      {thread.backlog && !row && <Updated time={thread.updated_at} by={thread.updated_by} className="ticket-when"/>}
      {row && <time className="ticket-when" dateTime={thread.updated_at} title={`${ago}, ${updated.toLocaleString()}`}><AgoWords text={ago}/></time>}
    </div>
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

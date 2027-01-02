import { Select } from './select';
import { AgentChip, ThreadCard, threadLabel, type SelectCard, type Thread } from './thread-card';
import { GitHubIssues } from './github-issues';
import { flushSync } from 'react-dom';
import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react';
import type { ReactNode } from 'react';
import { useFolderLabel } from './folder-names';
import { setupNeeds } from './setup-checklist';
import { RepositoryField } from './repository-field';
import { agentLabel, AgentField, threadAgentLabel, type AgentChoice } from './agent-field';
import { startNextRequestFrom } from './request-templates';
import { saveLastPair, backlogOpen, saveBacklogOpen, loadDrafts, loadFolded, loadTrayOpen, saveDrafts, saveFolded, saveTrayOpen, type StoredDraft, type TicketDetails } from './draft-storage';
import { checkPlan, planOptions, TaskPlan, type PlannedTask } from './task-plan';
import { agentValue, anyAgent, AssigneePicker, assigneeOptions, parseAssignee } from './assignee-picker';
import { assignmentBlock, RequestComposer, type TicketRequest } from './request-composer';
import type { ThreadAssign } from './assignee-picker';
import type { Person } from './thread-owner';
import { cardMove, gapsFor, laneOrder, ownQuestion, priorities, priorityName, threadLane, type BoardLane, type Priority, type SortOrder } from './board-order';
import { matchesDueFilter, type DueFilter } from './due-dates';
import { useNarrowScreen } from './phone-fold';
import { Icon, IconButton, IconLink, Tooltip, type IconName } from './icons';
import { MenuButton, Sheet, useLayer, useMenuOpening, useShortcut } from './layer';
import { dockedReview, phoneLayout } from './layout';
import { personWorking, requestStatus, StateMark, statuses, type StatusKey } from './status';
import { announce, useAnnounce } from './announcer';
import { boardLabels, movable, sameLabel, savePlace, useTicketFields } from './ticket-fields';
import { BoardLanes } from './board-lanes';
import { ToastSlot } from './actions';
import { useBoardMove } from './board-move';
import { CardMenu, type CardMenuView, type Move } from './card-menu';
import { FailedTickets, QuickAdd } from './quick-add';
import { discardQuickTicket, sendQuickTicket, setQuickTickets, ticketRequestKey, useQuickTickets } from './quick-tickets';
import { useLatestCallback } from './use-latest-callback';
import { Page } from './page';
import { personTurn, TurnFace } from './turn';
import { CheckPicker } from './ticket-steps';
import { criteriaError, criterionLines } from './ticket-criteria';

export type ThreadRequest = { plan?: PlannedTask[]; start?: boolean; checker?: string; criteria?: string[]; repository: string; task: string; agent?: string; details?: TicketDetails };
// goalID is attached after the request is queued; it is never part of the create body.
type Draft = StoredDraft & { error?: string };

function matchesThreadQuery(thread: Thread, query: string) {
  const needle = query.trim().toLowerCase();
  return !needle || thread.id.toLowerCase().includes(needle) || (thread.title ?? '').toLowerCase().includes(needle);
}

// matchesOwnerFilter keeps the rows for the owner filter: any, me, none, or id:<person> for one person.
function matchesOwnerFilter(thread: Thread, filter: string) {
  if (filter === 'any') return true;
  if (filter === 'me') return thread.owner_mine === true;
  if (filter === 'none') return !thread.owner;
  return thread.owner === filter.slice('id:'.length);
}

const matchesPriorityFilter = (thread: Thread, filter: string) => filter === 'any' || (filter === 'none' ? !thread.priority : thread.priority === filter);
const matchesLabelFilter = (thread: Thread, filter: string) => filter === 'any'
  || (filter === 'none' ? !thread.labels?.length : !!thread.labels?.some((label) => sameLabel(label, filter.slice('is:'.length))));

const waitsForMe = (thread: Thread) => !!personTurn(thread)?.mine;
// The lane and the note about hidden requests say "you" only when everything they count waits for you.
const needsWord = (rows: Thread[]) => rows.every(waitsForMe) ? statuses.needs_you.word : 'Needs attention';

type Group = { id: BoardLane; word: string; icon: IconName; tone: string };
// The DOM order is also the keyboard order. On a phone, questions go first.
// Failed sits above the lanes. Done folds below them off the full board; Stopped always folds.
const todoGroup: Group = { id: 'todo', ...statuses.todo };
const boardLanes: Group[] = [
  { id: 'work', ...statuses.working },
  { id: 'attention', ...statuses.needs_you },
  { id: 'finished', ...statuses.review },
];
const failedGroup: Group = { id: 'failed', ...statuses.failed };
const rowGroups: Group[] = [
  { id: 'done', ...statuses.done },
  { id: 'stopped', ...statuses.stopped },
];
// laneStatus is the status each lane or row group names in its heading.
const laneStatus: Record<BoardLane, StatusKey> = { backlog: 'todo', todo: 'todo', attention: 'needs_you', finished: 'review', work: 'working', failed: 'failed', done: 'done', stopped: 'stopped' };
const dueWords: Record<Exclude<DueFilter, 'any'>, string> = { overdue: 'Overdue', week: 'Due in the next 7 days', none: 'No due date' };

// news names the statuses worth a word when a request reaches them without the person doing anything.
const news: Partial<Record<StatusKey, string>> = { needs_you: 'needs you', failed: 'failed', review: 'is ready to review' };

// useBoardNews announces, once, each request that has newly come to need the person, failed or become ready to
// review. A refresh prepends arrivals, whereas older pages append history. Switching scope starts a new baseline.
function useBoardNews(threads: Thread[], scope: string, loading: boolean) {
  const previousScope = useRef(scope);
  const seen = useRef<Map<string, StatusKey> | null>(null);
  useEffect(() => {
    const now = new Map(threads.map((thread) => [thread.id, requestStatus(thread).key]));
    if (loading) return;
    const before = previousScope.current === scope ? seen.current : null;
    previousScope.current = scope;
    seen.current = now;
    if (!before) return;
    let arrival = true;
    for (const thread of threads) {
      const status = now.get(thread.id)!;
      const was = before.get(thread.id);
      if (was) arrival = false;
      // Only a person who can act hears that a request needs them.
      if ((!was && (!arrival || status !== 'needs_you')) || was === status || !news[status] || (status === 'needs_you' && (thread.mine === false || !!thread.delivery && !waitsForMe(thread)))) continue;
      announce(`${threadLabel(thread)} ${news[status]}`);
    }
  }, [threads, scope, loading]);
}

// useCalmly holds back something that would push the cards down while the mouse points at one of them. It shows when the
// mouse leaves the cards. A person who types is not pointing.
const pointing = () => !!document.querySelector('.ticket-lanes .request-card:hover') && matchMedia('(hover: hover)').matches && !document.activeElement?.matches('input, textarea');
function useCalmly(wanted: boolean) {
  const [shown, setShown] = useState(wanted);
  if (shown && !wanted) setShown(false);
  useLayoutEffect(() => {
    if (!wanted || shown) return;
    const look = () => { if (!pointing()) setShown(true); };
    look();
    window.addEventListener('pointermove', look);
    window.addEventListener('keyup', look);
    return () => {
      window.removeEventListener('pointermove', look);
      window.removeEventListener('keyup', look);
    };
  }, [wanted, shown]);
  return wanted && shown;
}

export function ThreadBoard({ me, operator, imported, onImported, supportsBacklog, loading = false, subtitle, messages, intro, label, footer, children, threads: loaded, emptyState, listError, onRefresh, selectedID, onSelect, onQueue, onAddTicket, onQuickAdd, onAskCheck, queueBlocked = false, queueSetup = null, repositories, agents, scope = 'mine', onScope, people = [], peopleLoaded = true, peopleError, morePages = false, assign }: {
  // loading is true until the first page of requests is here, so no lane claims to be empty before that.
  me?: string; supportsBacklog?: boolean;
  operator?: boolean; imported?: boolean; onImported?: () => void;
  loading?: boolean;
  // subtitle sits under the page title; messages are the page's own notices.
  subtitle?: ReactNode;
  messages?: ReactNode;
  // intro opens the page body above the board; label names the page region; footer closes the board (paging and the
  // request peek); children follow the board.
  intro?: ReactNode;
  label: string;
  footer?: ReactNode;
  children?: ReactNode;
  threads: Thread[];
  emptyState: (searching: boolean) => ReactNode;
  listError?: ReactNode;
  onRefresh: () => Promise<boolean>;
  selectedID?: string;
  onSelect: SelectCard;
  onQueue: (request: ThreadRequest, key: string, goalID?: string) => Promise<void>;
  // onAddTicket adds a ticket that no agent works on yet; it rejects with a message to show in the composer.
  onAddTicket: (ticket: TicketRequest, key: string, goalID: string | undefined, signal: AbortSignal) => Promise<void>;
  // onQuickAdd does the same for the title field in Todo, without a toast.
  onQuickAdd: (ticket: TicketRequest, key: string) => Promise<void>;
  // onAskCheck sends the request page's check follow-up for a finished card; it rejects with a message to show on the card.
  onAskCheck?: (id: string) => Promise<void>;
  queueBlocked?: boolean;
  // queueSetup is shown above the drafts while queueBlocked is set; it says how to finish agent setup.
  queueSetup?: ReactNode;
  repositories?: string[];
  agents?: AgentChoice[];
  // scope is which requests the board lists; onScope is set only for submitters, who can switch it.
  scope?: 'mine' | 'project';
  onScope?: (scope: 'mine' | 'project') => void;
  // people fills the owner filter; morePages is true when older requests exist beyond the loaded rows.
  people?: Person[];
  // peopleLoaded is false until that list is read.
  peopleLoaded?: boolean;
  peopleError?: { retry: () => void; pending: boolean };
  morePages?: boolean;
  // assign lets a card's Assignee picker save a pick; without it cards show the assignee only.
  assign?: ThreadAssign;
}) {
  const folderLabel = useFolderLabel();
  // Changes still being saved show at once. While a card is dragged the board holds still: what others change waits
  // until the drop.
  const withFields = useTicketFields();
  const [held, setHeld] = useState<Thread[] | null>(null);
  const threads = useMemo(() => {
    if (!held) return loaded.map(withFields);
    // A drag freezes the order, not access to the projects in it.
    return onScope ? held.filter(row => !row.project || repositories?.includes(row.project)) : held;
  }, [held, loaded, withFields, onScope, repositories]);
  // An older server keeps no order, priority or labels, so the board leaves those controls out.
  const kanban = threads.some(movable);
  const [drafts, setDrafts] = useState<Draft[]>(loadDrafts);
  const [trayOpen, setTrayOpen] = useState(loadTrayOpen);
  useEffect(() => saveDrafts(drafts), [drafts]);
  const phone = useNarrowScreen(phoneLayout);
  const hasBacklog = supportsBacklog || threads.some(thread => thread.backlog !== undefined);
  const narrow = useNarrowScreen('(width < 941px)');
  // Only the side list stays open between visits. A sheet would cover the Board.
  const [expanded, setExpanded] = useState(backlogOpen);
  const [sheetOpen, setSheetOpen] = useState(false);
  const showBacklog = hasBacklog && (narrow ? sheetOpen : expanded);
  const backlogButton = useRef<HTMLButtonElement>(null);
  const toggleBacklog = useCallback((open: boolean) => {
    if (narrow) setSheetOpen(open);
    else {
      setExpanded(open);
      saveBacklogOpen(open);
    }
    if (!open) backlogButton.current?.focus();
    else requestAnimationFrame(() => document.querySelector('.ticket-lanes')?.scrollTo(0, 0));
  }, [narrow]);

  const [filtersOpen, setFiltersOpen] = useState(false);
  const filters = useRef<HTMLElement>(null);
  const filterButton = useRef<HTMLButtonElement>(null);
  useLayer(filters, filtersOpen, {
    close: () => {
      const search = filters.current?.querySelector('input');
      if (search === document.activeElement && search?.value) setQuery('');
      else setFiltersOpen(false);
    },
    returnFocus: () => filterButton.current,
  });
  useEffect(() => {
    if (!filtersOpen) return;
    function outside(event: Event) {
      const node = event.target as Node;
      if (!filters.current?.contains(node) && !filterButton.current?.contains(node)) setFiltersOpen(false);
    }
    // The inline phone panel must not move the pressed result away before its click.
    const dismiss = phone ? 'click' : 'pointerdown';
    document.addEventListener(dismiss, outside, true);
    return () => document.removeEventListener(dismiss, outside, true);
  }, [filtersOpen, phone]);
  const [folded, setFolded] = useState(loadFolded);
  function fold(id: BoardLane, close: boolean) {
    const next = close ? [...folded, id] : folded.filter((item) => item !== id);
    saveFolded(next);
    setFolded(next);
  }
  const [query, setQuery] = useState('');
  // waitingOnly keeps only the requests whose next step is mine.
  const [waitingOnly, setWaitingOnly] = useState(false);
  // hasWaited keeps that button on the page after the last such request is done, so it never goes away under a finger or
  // the keyboard focus.
  const [hasWaited, setHasWaited] = useState(false);
  const [ownerFilter, setOwnerFilter] = useState('any');
  // sortOrder 'newest' is the board's own order: by place, which starts newest first. An older server only has newest first.
  const [sortOrder, setSortOrder] = useState<SortOrder>('newest');
  const [priorityFilter, setPriorityFilter] = useState('any');
  // labelFilter is any, none, or is:<label>.
  const [labelFilter, setLabelFilter] = useState('any');
  const { opening: cardMenu, begin: setCardMenu, close: closeCardMenu } = useMenuOpening<{ thread: Thread; view: CardMenuView }>();
  const quick = useQuickTickets();
  const quickButton = useRef<HTMLButtonElement>(null);
  const wide = useNarrowScreen(dockedReview);
  const [dueFilter, setDueFilter] = useState<DueFilter>('any');
  const editReturn = useRef<string | null>(null);
  const moreButtons = useRef(new Map<string, HTMLElement>());
  const editField = useRef<HTMLTextAreaElement | null>(null);
  const [editing, setEditing] = useState<string | null>(null);
  const [editTask, setEditTask] = useState('');
  const [editCriteria, setEditCriteria] = useState('');
  const editIssue = criteriaError(criterionLines(editCriteria));
  const [editRepository, setEditRepository] = useState('');
  const [editPlan, setEditPlan] = useState<PlannedTask[]>([]);
  const editPlanOptions = planOptions(people, agents, me);
  const editPlanCheck = checkPlan(editPlan, editPlanOptions);
  const [editChecker, setEditChecker] = useState('');
  const [editAgent, setEditAgent] = useState('');
  const [pending, setPending] = useState<string | null>(null);
  const [dragging, setDragging] = useState<string | null>(null);
  const [overWork, setOverWork] = useState(false);
  // asking names the card whose check is being asked for; one is sent at a time.
  const [asking, setAsking] = useState<string | null>(null);
  const [cardErrors, setCardErrors] = useState<Record<string, string>>({});
  const inFlight = useRef(false);
  const draggedKey = useRef<string | null>(null);
  const ticketButtons = useRef(new Map<string, HTMLButtonElement>());
  const waitingButton = useRef<HTMLButtonElement>(null);
  // detachedFocus is the card that left its place with the focus in it. ids are the cards the focus may go to, best
  // first: the same card in its new place, the ones after it, then the ones before it.
  const detachedFocus = useRef<{ ids: string[]; button: HTMLButtonElement } | null>(null);

  const registerTicket = useCallback((button: HTMLButtonElement | null) => {
    if (!button) return;
    const id = button.dataset.threadId!;
    ticketButtons.current.set(id, button);
    return () => {
      // A lane change or a filter unmounts the card. Capture focus and the reading order before React removes it.
      if (button.closest('article')?.contains(document.activeElement)) {
        const shown = [...document.querySelectorAll<HTMLElement>('.ticket-board [data-thread-id]')];
        const at = shown.indexOf(button);
        detachedFocus.current = { button, ids: [button, ...shown.slice(at + 1), ...shown.slice(0, at).reverse()].map((item) => item.dataset.threadId!) };
      }
      ticketButtons.current.delete(id);
    };
  }, []);

  useLayoutEffect(() => {
    const previous = detachedFocus.current;
    detachedFocus.current = null;
    if (!previous || previous.button.isConnected || document.activeElement !== document.body) return;
    const id = previous.ids.find((item) => ticketButtons.current.has(item));
    if (id) ticketButtons.current.get(id)!.focus({ preventScroll: id === previous.ids[0] });
    else (waitingButton.current?.offsetWidth ? waitingButton.current : filterButton.current)?.focus();
  });

  useLayoutEffect(() => {
    if (editing) editField.current?.focus();
    else if (editReturn.current) {
      moreButtons.current.get(editReturn.current)?.querySelector('button')?.focus({ preventScroll: true });
      editReturn.current = null;
    }
  }, [editing]);

  function discardDraft(key: string) {
    const at = drafts.findIndex(row => row.key === key);
    const peer = drafts[at + 1] ?? drafts[at - 1];
    flushSync(() => setDrafts(rows => rows.filter(row => row.key !== key)));
    (peer && moreButtons.current.get(peer.key)?.querySelector('button') || quickButton.current || filterButton.current)?.focus();
    announce('Draft discarded');
  }

  function create(draft: Draft, assign: boolean) {
    setDrafts((rows) => [...rows, draft]);
    if (assign) void queue(draft);
  }

  function blocked(draft: Draft) {
    const { agent, checker, criteria, repository } = draft.request;
    if (draft.request.start === false) return repository ? undefined : 'Choose a project.';
    if (checker && (!agent || agent === checker || !criteria?.length)) return 'Choose different agents and add success criteria.';
    return assignmentBlock({ repositories, agents, queueBlocked }, repository, agent) || (checker && assignmentBlock({ repositories, agents, queueBlocked }, repository, checker));
  }

  function endDrag() {
    draggedKey.current = null;
    setDragging(null);
    setOverWork(false);
  }

  async function queue(draft?: Draft) {
    if (!draft || inFlight.current || blocked(draft)) return;
    const { key } = draft;
    inFlight.current = true;
    endDrag();
    setPending(key);
    setDrafts((rows) => rows.map((row) => row.key === key ? { ...row, error: undefined } : row));
    try {
      await onQueue(draft.request, draft.requestKey, draft.goalID);
      saveLastPair(draft.request.repository, draft.request.agent, draft.request.checker);
      setDrafts((rows) => rows.filter((row) => row.key !== key));
    } catch (error) {
      const message = error instanceof TypeError ? 'Could not reach Factory.' : (error as Error).message;
      setTrayOpen(true);
      setDrafts((rows) => rows.map((row) => row.key === key ? { ...row, error: message } : row));
      announce(`Not sent. ${message}`, 'assertive');
    } finally {
      inFlight.current = false;
      setPending(null);
    }
  }

  // askCheck asks for a check from the card's menu, without opening the request. A refusal shows on the card and is read at once.
  async function askCheck(id: string) {
    if (!onAskCheck || asking !== null) return;
    setAsking(id);
    setCardErrors((rows) => { const next = { ...rows }; delete next[id]; return next; });
    try {
      await onAskCheck(id);
      // The card moves to Working; focusing its open button lets the lane-change handling keep keyboard focus on the
      // card. Focus that has gone elsewhere meanwhile stays there.
      const button = ticketButtons.current.get(id);
      const active = document.activeElement;
      if (active === document.body || button?.closest('article')?.contains(active)) button?.focus({ preventScroll: true });
    } catch (error) {
      setCardErrors((rows) => ({ ...rows, [id]: (error as Error).message }));
      announce((error as Error).message, 'assertive');
    } finally {
      setAsking(null);
    }
  }

  const quickFocus = () => (document.querySelector<HTMLElement>('.quick-add input') ?? quickButton.current ?? document.querySelector<HTMLElement>('.empty-requests button') ?? filterButton.current)?.focus();
  const retryButton = useRef<HTMLElement | null>(null);
  useLayoutEffect(() => {
    const button = retryButton.current;
    if (!button || button.isConnected) return;
    retryButton.current = null;
    if (document.activeElement === document.body) quickFocus();
  }, [quick.failed]);

  const awaitingAnswer = threads.filter(ownQuestion);
  const visible = threads.filter(thread => (!waitingOnly || waitsForMe(thread)) && matchesThreadQuery(thread, query) && matchesOwnerFilter(thread, ownerFilter) && matchesDueFilter(thread.due_date, requestStatus(thread).key === 'done', dueFilter)
    && matchesPriorityFilter(thread, priorityFilter) && matchesLabelFilter(thread, labelFilter));
  const filtered = ownerFilter !== 'any' || dueFilter !== 'any' || priorityFilter !== 'any' || labelFilter !== 'any';
  const noMatches = !loading && !listError && (filtered || !!query.trim()) && !visible.length;
  const noResults = morePages ? 'No matching tickets in the loaded history' : 'No matching tickets';
  useAnnounce(noMatches && noResults);
  useBoardNews(threads, scope, loading);

  const draftsTray = scope === 'mine' && drafts.length > 0 && <details className="drafts-tray ticket-lane" open={trayOpen}>
    <summary className="lane-heading" title="Kept in this tab until you send, discard or sign out." onClick={event => {
      // Persist before a reload can interrupt the browser's deferred toggle event.
      event.preventDefault();
      saveTrayOpen(!trayOpen);
      setTrayOpen(!trayOpen);
    }}><Icon name="edit"/><h2>Drafts</h2><span className="lane-count">{drafts.length}</span><Icon name="next"/></summary>
    <section aria-label="Drafts">
      <div className="ticket-stack">
      {drafts.map((draft) => {
        const reason = blocked(draft);
        // A draft that held a plan starts no agent until the person picks one.
        const unstarted = !!draft.request.plan || draft.request.start === false;
        return <article className={`ticket draft-ticket${dragging === draft.key ? ' is-dragging' : ''}`} key={draft.key}
        draggable={!reason && pending === null && editing === null} onDragStart={(event) => {
          if (inFlight.current) { event.preventDefault(); return; }
          draggedKey.current = draft.key;
          event.dataTransfer.effectAllowed = 'move';
          event.dataTransfer.setData('application/x-factory-draft', draft.key);
          setDragging(draft.key);
        }} onDragEnd={endDrag}>
        {editing === draft.key ? <form className="draft-form" onKeyDown={(event) => {
          if (event.key === 'Escape' && !event.defaultPrevented && !event.nativeEvent.isComposing) {
            event.preventDefault();
            setEditing(null);
          }
        }} onSubmit={(event) => {
          event.preventDefault();
          if (!editTask.trim() || !editRepository.trim()) return;
          const criteria = criterionLines(editCriteria);
          if (editIssue || editPlanCheck.incomplete) return;
          const changed = JSON.stringify(editPlan) !== JSON.stringify(draft.request.plan ?? []) || editChecker !== (draft.request.checker ?? '') || criteria.join('\n') !== (draft.request.criteria ?? []).join('\n') || editTask !== draft.request.task || editRepository.trim() !== draft.request.repository || editAgent !== (draft.request.agent ?? '');
          const planned = !!editPlan.length;
          const agent = planned || editAgent === anyAgent ? '' : editAgent;
          const request: ThreadRequest = { ...(planned ? { plan: editPlan, start: editPlan.some(row => row.who.startsWith('agent:')) } : unstarted && !editAgent ? { start: false } : {}), checker: !planned && criteria.length && editChecker || undefined, ...(criteria.length ? { criteria } : {}), details: draft.request.details, repository: editRepository.trim(), task: editTask, ...(agent ? { agent } : {}) };
          const requestKey = changed ? ticketRequestKey() : draft.requestKey;
          setDrafts((rows) => rows.map((row) => row.key === draft.key ? { key: row.key, requestKey, request, goalID: request.repository === row.request.repository ? row.goalID : undefined, error: changed ? undefined : row.error } : row));
          setEditing(null);
        }}>
          <RepositoryField id={`edit-repo-${draft.key}`} label="Edit project" repositories={repositories} value={editRepository} onChange={setEditRepository}/>
          {!editPlan.length && (!unstarted ? <AgentField id={`edit-agent-${draft.key}`} agents={agents} value={editAgent} onChange={setEditAgent}/>
            : !!agents?.length && <AssigneePicker id={`edit-agent-${draft.key}`} value={editAgent && agentValue(editAgent)} options={assigneeOptions([], agents)} onPick={value => {
              const choice = parseAssignee(value);
              const name = choice.kind === 'agent' ? choice.name : '';
              setEditAgent(name);
              if (!name || name === anyAgent || name === editChecker) setEditChecker('');
            }}/>)}
          {!!criterionLines(editCriteria).length && (editChecker || editAgent && editAgent !== anyAgent && (agents?.length ?? 0) > 1) && <CheckPicker agents={agents} builder={editAgent} checker={editChecker} change={setEditChecker}/>}
          <label htmlFor={`edit-task-${draft.key}`}>Edit specification</label>
          <textarea ref={editField} id={`edit-task-${draft.key}`} value={editTask} rows={8} maxLength={262144} required onChange={(event) => setEditTask(event.target.value)}/>
          <label htmlFor={`edit-criteria-${draft.key}`}>Success criteria</label>
          <textarea className="edit-criteria" id={`edit-criteria-${draft.key}`} value={editCriteria} rows={2} placeholder="One per line" aria-invalid={!!editIssue} aria-describedby={editIssue ? `criteria-issue-${draft.key}` : undefined} onChange={(event) => setEditCriteria(event.target.value)}/>
          {editIssue && <p id={`criteria-issue-${draft.key}`} className="draft-error" data-message="error">{editIssue}</p>}
          {draft.request.plan && <TaskPlan plan={editPlan} options={editPlanOptions} change={setEditPlan} busy={false}/>}
          {editPlanCheck.error && <p className="draft-error" data-message="error">{editPlanCheck.error}</p>}
          {draft.error && <p className="muted">A previous ticket may already have started work. Changing this specification creates a new ticket; it does not cancel earlier work.</p>}
          <button type="submit" disabled={editPlanCheck.incomplete}>Save changes</button><button type="button" className="secondary" onClick={() => setEditing(null)}>Cancel edit</button>
        </form> : <p className="draft-task">{draft.request.task}</p>}
        {draft.error && <p className="draft-error" data-message="error">{draft.error}</p>}
        {editing !== draft.key && <div className="ticket-label">
          {draft.request.checker && <span>Check: {agentLabel(agents, draft.request.checker)}</span>}
          {draft.request.agent && <AgentChip name={agentLabel(agents, draft.request.agent) ?? draft.request.agent} avatarOnly/>}
          <span className="ticket-project"><span className="visually-hidden">Project: </span>{folderLabel(draft.request.repository).text}</span>
          {!!draft.request.criteria?.length && <span className="criteria-open"><Icon name="checklist"/>{draft.request.criteria.length}<span className="visually-hidden"> success criteria</span></span>}
          <button type="button" className="secondary" aria-disabled={pending !== null || !!reason} disabled={!!reason} aria-describedby={reason ? `queue-blocked-${draft.key}` : undefined} onClick={() => void queue(draft)}>{pending === draft.key ? 'Sending…' : 'Send'}</button>
          <span className="draft-more-slot" ref={(element) => { if (element) moreButtons.current.set(draft.key, element); else moreButtons.current.delete(draft.key); }}>
            <MenuButton label="More" className="draft-more" menuClassName="draft-options">
              <IconButton icon="edit" label="Edit" disabled={pending !== null} onClick={() => { editReturn.current = draft.key; setEditing(draft.key); setEditPlan(draft.request.plan ?? []); setEditTask(draft.request.task); setEditCriteria((draft.request.criteria ?? []).join('\n')); setEditRepository(draft.request.repository); setEditAgent(draft.request.agent ?? ''); setEditChecker(draft.request.checker ?? ''); }} />
              <IconButton icon="trash" label="Discard" disabled={pending === draft.key} onClick={() => discardDraft(draft.key)} />
            </MenuButton>
          </span>
        </div>}
        {editing !== draft.key && reason && <p className="muted disabled-reason" id={`queue-blocked-${draft.key}`}>{reason}</p>}
        </article>;
      })}
      </div>
    </section>
  </details>;
  const fullBoard = !phone && !waitingOnly && !noMatches && !selectedID;
  // A card shows the one name that tells the board's tickets apart: the project when they are in several, the folder
  // when all of them are in one project, and none when they share a folder. The ticket itself shows both.
  const places = [...new Set(threads.flatMap(thread => thread.project ? [thread.project] : []))].map(folderLabel);
  const severalProjects = new Set(places.map(({ project, alias }) => project?.id ?? alias)).size > 1;
  const cardProject = (alias?: string) => {
    if (!alias || places.length < 2) return {};
    const { project, folder } = folderLabel(alias);
    if (!severalProjects) return { project: folder };
    return { project: project?.name ?? folder, projectID: project?.id ?? alias, picture: project?.picture };
  };
  const firstAnswer = laneOrder(awaitingAnswer, 'attention', sortOrder, kanban)[0]?.id;
  const [visibleAnswer, setVisibleAnswer] = useState<string>();
  useEffect(() => {
    const button = firstAnswer && ticketButtons.current.get(firstAnswer);
    if (!button || button !== document.querySelector('[data-lane="attention"] .ticket-open')) {
      setVisibleAnswer(undefined);
      return;
    }
    const header = document.querySelector('.page-head')!;
    let observer: IntersectionObserver | undefined;
    const resize = new ResizeObserver(() => {
      observer?.disconnect();
      const top = header.getBoundingClientRect().bottom;
      // A fully visible title can round to a ratio just below one.
      const threshold = 0.999;
      observer = new IntersectionObserver(entries => setVisibleAnswer(entries[entries.length - 1].intersectionRatio >= threshold ? firstAnswer : undefined), {
        rootMargin: `-${top}px 0px 0px`, threshold,
      });
      observer.observe(button);
    });
    resize.observe(header);
    return () => { resize.disconnect(); observer?.disconnect(); };
  }, [firstAnswer, threads, query, ownerFilter, dueFilter, priorityFilter, labelFilter, sortOrder, waitingOnly, fullBoard, phone]);
  const laneRows = (id: BoardLane) => laneOrder(visible, id, sortOrder, kanban);
  const spots = (id: string, group: BoardLane) => gapsFor(laneRows(group), id, group);
  const editable = (thread: Thread) => movable(thread) && !!assign && (thread.mine !== false || !!thread.owner_mine);
  const rowOf = (id: string) => threads.find((thread) => thread.id === id);
  const openButton = (id: string) => ticketButtons.current.get(id) ?? null;
  // place puts a card in the gap at index of its lane, where 0 is above the first card.
  function place(id: string, group: BoardLane, index: number) {
    const rows = laneRows(group);
    const move = cardMove(rows, id, group, index);
    if (!move || !assign) return false;
    const saved = savePlace(move.thread, move.to, move.from, `Moved to ${move.place + 1} of ${rows.length} in ${group === 'backlog' ? 'Backlog' : statuses[laneStatus[group]].word}`, assign);
    // A refused move can put the card several screens back. Follow it only while focus is still there.
    const reveal = () => requestAnimationFrame(() => {
      const button = openButton(id);
      if (button === document.activeElement) button?.closest('article')?.scrollIntoView({ block: 'nearest', inline: 'nearest' });
    });
    reveal();
    void saved.then(({ ok }) => { if (!ok) reveal(); });
    return true;
  }
  const canTransfer = (thread?: Thread) => !!thread && !!hasBacklog && editable(thread) && (!thread.owner || !!thread.owner_mine) && requestStatus(thread).key === 'todo';
  function transfer(id: string, target: 'todo' | 'backlog', index = 0, control = false) {
    const thread = rowOf(id);
    if (!thread || !assign || !canTransfer(thread) || threadLane(thread) === target) return false;
    const later = target === 'backlog';
    const manual = sortOrder === 'newest';
    const from = manual ? laneRows(later ? 'todo' : 'backlog') : [];
    const at = from.findIndex(row => row.id === id);
    const to = manual ? laneRows(target) : [];
    if (later && !control && !showBacklog) toggleBacklog(true);
    if (!later && narrow) setSheetOpen(false);
    void savePlace(thread, { above: to[index - 1], below: to[index], backlog: later },
      { above: from[at - 1], below: from[at + 1], backlog: !later }, later ? 'Moved to Backlog' : 'Moved to Todo', assign);
    requestAnimationFrame(() => {
      if (control && !showBacklog) backlogButton.current?.focus();
      else openButton(id)?.focus();
    });
    return true;
  }
  const openingForWork = useRef<Thread | undefined>(undefined);
  function assignCard(id: string, thread = rowOf(id)) {
    if (!thread || !editable(thread) || requestStatus(thread).key !== 'todo') return;
    if (thread.github_number) return onSelect(id);
    if (thread.owner_mine && assign?.work) {
      void assign.work(thread, true);
      return;
    }
    const trigger = document.getElementById(`assignee-${id}`);
    trigger?.focus();
    openingForWork.current = thread;
    trigger?.click();
    openingForWork.current = undefined;
  }
  function moveCard(thread: Thread, opening: Thread, move: Move) {
    const { id } = thread;
    if (move === 'working') return assignCard(id, opening);
    if (move === 'backlog' || move === 'todo' && thread.backlog) return transfer(id, move);
    if (move === 'todo') return void assign?.work?.(opening, false);
    const group = threadLane(thread);
    const [first, last] = spots(id, group);
    const at = laneRows(group).findIndex((row) => row.id === id);
    place(id, group, move === 'top' ? first : move === 'bottom' ? last : move === 'up' ? at - 1 : at + 2);
  }
  function movesFor(thread: Thread): Move[] {
    const group = threadLane(thread);
    const working: Move[] = group === 'todo' || group === 'backlog' ? ['working'] : personWorking(thread) && assign?.work ? ['todo'] : [];
    if (canTransfer(thread)) working.push(thread.backlog ? 'todo' : 'backlog');
    if (sortOrder !== 'newest') return working;
    const [first, last] = spots(thread.id, group);
    const at = laneRows(group).findIndex((row) => row.id === thread.id);
    if (at < 0 || folded.includes(group)) return [];
    return [...working, ...(at > first ? ['top', 'up'] as const : []), ...(at < last - 1 ? ['down', 'bottom'] as const : [])];
  }
  const { drag, landing, handlers } = useBoardMove(kanban, {
    manual: sortOrder === 'newest',
    blocked: (id) => {
      const thread = rowOf(id);
      if (!thread || !editable(thread)) return 'Only its owner can move this card.';
      return undefined;
    },
    spots,
    onStart: () => {
      setHeld(threads);
      // The long press that lifts a card opened its menu first.
      closeCardMenu();
    },
    onEnd: () => setHeld(null),
    onReorder: place,
    canTransfer: id => canTransfer(rowOf(id)),
    onTransfer: transfer,
    onAssign: assignCard,
    onTodo: (id) => {
      const thread = rowOf(id);
      if (!thread || !personWorking(thread) || !assign?.work) return false;
      void assign.work(thread, false);
      return true;
    },
    onStep: (id, group, step) => {
      const at = laneRows(group).findIndex((row) => row.id === id);
      if (!place(id, group, step < 0 ? at - 1 : at + 2)) announce(step < 0 ? 'Already at the top' : 'Already at the bottom');
    },
    onMenu: (id) => { const thread = rowOf(id); if (thread && (editable(thread) || thread.mine !== false || thread.owner_mine)) setCardMenu({ thread, view: 'menu' }); },
  });
  const accepts = drag?.from === 'todo' && canTransfer(rowOf(drag.id));
  const hovering = accepts && drag?.control;
  useEffect(() => {
    if (!hovering || expanded || narrow) return;
    const timer = window.setTimeout(() => toggleBacklog(true), 500);
    return () => window.clearTimeout(timer);
  }, [hovering, expanded, narrow, toggleBacklog]);
  useEffect(() => {
    if (!showBacklog || narrow || drag || selectedID) return;
    const escape = (event: KeyboardEvent) => {
      if (event.key === 'Escape' && !event.defaultPrevented && !event.isComposing && !(event.target as Element)?.closest?.('input, textarea')) toggleBacklog(false);
    };
    document.addEventListener('keydown', escape);
    return () => document.removeEventListener('keydown', escape);
  }, [showBacklog, narrow, drag, selectedID, toggleBacklog]);
  // P and L act on the card with focus, then the one under the pointer, then the open request.
  function openMarks(view: 'priority' | 'labels') {
    const card = document.activeElement?.closest('.request-card') ?? document.querySelector('.request-card:hover');
    const id = card?.querySelector<HTMLElement>('.ticket-open')?.dataset.threadId;
    const thread = id ? rowOf(id) : undefined;
    if (thread && editable(thread)) setCardMenu({ thread, view });
    else if (!card) document.querySelector<HTMLElement>(`.ticket-marks [data-mark="${view}"]`)?.click();
  }
  useShortcut('p', () => openMarks('priority'));
  useShortcut('l', () => openMarks('labels'));
  const menuThread = cardMenu ? rowOf(cardMenu.thread.id) : undefined;
  // A card draws again only when something it shows changed, so what it gets here stays the same between renders.
  const selectCard = useLatestCallback((...args: Parameters<SelectCard>) => {
    setSheetOpen(false);
    onSelect(...args);
  });
  const checkCard = useLatestCallback((id: string) => { void askCheck(id); });
  const openMenu = useLatestCallback((id: string) => {
    const thread = rowOf(id);
    if (thread) setCardMenu({ thread, view: 'menu' });
  });
  const assigned = useLatestCallback((id: string, fields: Partial<Thread>) => assign?.changed(id, fields));
  const refresh = useLatestCallback((id: string) => assign?.refresh?.(id));
  const canAssign = !!assign;
  const assignPeople = assign?.people;
  const assignAgents = assign?.agents;
  const assignCSRF = assign?.csrf;
  const self = assign?.self;
  const work = useLatestCallback((thread: Thread, working: boolean) => assign?.work?.(thread, working) ?? Promise.resolve());
  const canWork = !!assign?.work;
  const cardAssign = useMemo<ThreadAssign | undefined>(() => canAssign ? { people: assignPeople ?? [], agents: assignAgents, csrf: assignCSRF ?? '', changed: assigned, refresh, self, work: canWork ? work : undefined, movingToWork: () => openingForWork.current } : undefined, [canAssign, assignPeople, assignAgents, assignCSRF, assigned, refresh, self, work, canWork]);
  // Each lane or row group names its status, so its cards leave out that chip.
  const cards = (rows: Thread[], group: BoardLane, row = false) => rows.map((thread) => <ThreadCard key={thread.id} thread={thread} selected={selectedID === thread.id}
    registerTicket={registerTicket} row={row} onSelect={selectCard} onCheck={onAskCheck && checkCard} asking={asking}
    error={cardErrors[thread.id]}
    {...cardProject(thread.project)} submitter={!!onScope} agentLabel={threadAgentLabel(agents, thread)} assign={cardAssign} laneStatus={laneStatus[group]}
    onMenu={openMenu} menuTools={!phone && (fullBoard || group !== 'done') && group !== 'stopped'} canMark={editable(thread)} menuOpen={menuThread?.id === thread.id}
    moving={drag?.id === thread.id} landing={landing === thread.id} shift={drag?.shifts?.[thread.id]}/>);
  const canAdd = !!repositories?.length;
  function toggleQuick() {
    // Pin the suggested project so a refresh cannot change the destination while someone types.
    const repository = quick.text ? quick.repository : [quick.repository, laneRows('todo').find(row => row.project)?.project, repositories?.[0]].find(name => name && repositories?.includes(name));
    flushSync(() => setQuickTickets({ open: !quick.open, repository: repository ?? '' }));
    if (!quick.open) quickFocus();
  }
  const heading = ({ id, word, tone }: Group, count: number) => <div className="lane-heading" data-tone={tone}>
    <StateMark state={laneStatus[id]} still={id === 'work' && count > 0 && laneRows(id).every(personWorking)}/><h2 id={`lane-${id}`}>{word}</h2><span className="lane-count">{count}</span>
    {id === 'todo' && canAdd && <IconButton ref={quickButton} icon="plus" label="Add to Todo" className="lane-add" aria-expanded={quick.open} onClick={toggleQuick}/>}
  </div>;
  // The lane a held card can be dropped on to start it or put it back. The card may leave the board while it is held.
  const heldRow = drag && rowOf(drag.id);
  const target = drag?.from === 'todo' || drag?.from === 'backlog' ? 'work' : drag?.from === 'work' && heldRow && personWorking(heldRow) ? 'todo' : undefined;
  const sortedDrop = sortOrder !== 'newest' && !drag?.control && canTransfer(heldRow ?? undefined) &&
    (drag?.from === 'todo' && drag.over === 'backlog' || drag?.from === 'backlog' && drag.over === 'todo') ? drag.over : undefined;
  const revealImports = useCallback(() => {
    setOwnerFilter(value => value === 'none' ? value : 'any');
    setDueFilter(value => value === 'none' ? value : 'any');
  }, []);
  useEffect(() => {
    if (imported) { revealImports(); toggleBacklog(true); onImported?.(); }
  }, [imported, onImported, revealImports, toggleBacklog]);
  const backlogRows = laneRows('backlog');
  const gap = (id: BoardLane) => drag?.over === id && drag.gap && <div aria-hidden="true" className="transfer-gap" style={drag.gap}/>;
  const backlog = <aside className="backlog-list" aria-labelledby="backlog-title" data-lane="backlog" data-drop={sortedDrop === 'backlog' ? 'assign' : undefined}>
    <div className="lane-heading">
      <h2 id="backlog-title">Backlog</h2>
      {canAdd && <IconButton icon="plus" label="Add to Backlog" className="lane-add" onClick={() => {
        setSheetOpen(false);
        startNextRequestFrom({ backlog: true, folders: repositories!, project: '' });
        document.getElementById('board-new-request')?.click();
      }}/>}
    </div>
    {/* Keep the header in place so the drop targets do not move under the pointer. */}
    {(!drag || backlogRows.length > 0) && <div className={backlogRows.length ? 'issue-entry' : 'issue-empty'}>
      {!backlogRows.length && <p className="muted">No tickets in Backlog</p>}
      {canAdd && assign && <GitHubIssues empty={!backlogRows.length} projects={repositories!} csrf={assign.csrf} operator={!!operator} added={() => { revealImports(); void onRefresh(); }}/>}
    </div>}
    <div className="ticket-stack">{cards(backlogRows, 'backlog')}{gap('backlog')}</div>
  </aside>;
  const lane = (group: Group) => {
    const rows = laneRows(group.id);
    const work = group.id === 'work';
    return <section className="ticket-lane" data-lane={group.id} data-drop={group.id === sortedDrop || group.id === target && drag?.over === target ? 'assign' : undefined} key={group.id} aria-labelledby={`lane-${group.id}`}>
      {heading(group.id === 'attention' ? { ...group, word: needsWord(rows) } : group, rows.length)}
      {group.id === 'todo' && quick.open && <QuickAdd repositories={repositories ?? []} repository={quick.repository}
        onRepository={(repository) => setQuickTickets({ repository })} text={quick.text} onText={(text) => setQuickTickets({ text })} onAdd={(ticket) => void sendQuickTicket(ticket, onQuickAdd)}
        onClose={() => {
          flushSync(() => setQuickTickets({ open: false }));
          quickFocus();
        }}/>}
      {group.id === 'todo' && <FailedTickets tickets={quick.failed} onRetry={(ticket) => {
        retryButton.current = document.activeElement as HTMLElement;
        void sendQuickTicket(ticket, onQuickAdd);
      }} onDiscard={(key) => { flushSync(() => discardQuickTicket(key)); quickFocus(); }}/>}
      {work && dragging && <div role="region" aria-label="Working drop zone" className={`work-drop${overWork ? ' is-over' : ''}`}
        onDragOver={(event) => {
          if (!draggedKey.current || inFlight.current) return;
          event.preventDefault();
          event.dataTransfer.dropEffect = 'move';
          setOverWork(true);
        }} onDragLeave={() => setOverWork(false)} onDrop={(event) => {
          if (!draggedKey.current || inFlight.current || event.dataTransfer.getData('application/x-factory-draft') !== draggedKey.current) return;
          event.preventDefault();
          void queue(drafts.find((draft) => draft.key === draggedKey.current));
        }}><Icon name="send"/></div>}
      <div className="ticket-stack">
        {cards(rows, group.id)}{gap(group.id)}
      </div>
    </section>;
  };
  // Done and Stopped fold away, and the choice lasts for this tab.
  const rowGroup = (group: Group) => {
    const rows = laneRows(group.id);
    const column = fullBoard && group.id === 'done';
    if (!rows.length && !column) return null;
    const open = !folded.includes(group.id);
    return <section className={column ? 'ticket-lane done-lane' : 'ticket-rows'} data-lane={group.id} key={group.id} aria-labelledby={`lane-${group.id}`}>
      <h2 className="lane-heading" data-tone={group.tone}>
        <button type="button" className="rows-toggle" aria-expanded={open} aria-controls={`rows-${group.id}`} onClick={() => fold(group.id, open)}>
          <StateMark state={laneStatus[group.id]}/><span id={`lane-${group.id}`}>{group.word}</span><span className="lane-count">{rows.length}</span><Icon name="next"/>
        </button>
      </h2>
      {open && <div className="ticket-stack" id={`rows-${group.id}`}>{cards(rows, group.id, !column)}</div>}
    </section>;
  };
  const failedRows = laneRows('failed');
  // All clear is about every loaded request, not just the ones the filter shows: a filter never hides that
  // something needs the person. When it does hide such requests, the Needs you slot says so and offers to show them.
  const needsYou = laneRows('attention').length;
  // While only what waits for me shows, that is the work a filter can hide, whatever its lane.
  const waitingCount = threads.filter(waitsForMe).length;
  if (waitingCount > 0 && !hasWaited) setHasWaited(true);
  const hidden = threads.filter(thread => (waitingOnly ? waitsForMe(thread) : threadLane(thread) === 'attention') && !visible.includes(thread));
  const hiddenNeedsYou = hidden.length;
  const hiddenWords = `${waitingOnly ? hiddenNeedsYou === 1 ? 'waits for' : 'wait for' : hiddenNeedsYou === 1 ? 'needs' : 'need'} ${hidden.every(waitsForMe) ? 'you' : 'attention'}`;
  const hiddenShown = useCalmly(hiddenNeedsYou > 0);
  const clear = !needsYou;
  // The lanes already count what is open, so this line only says what they do not: a wait for an agent, or that nothing is open.
  const open = threads.filter(thread => thread.mine !== false && !thread.completed_at);
  const waiting = open.filter(thread => thread.waiting).length;
  // The full board always shows its five columns. showTodo and shownLanes are for the smaller ones: a phone, a search that
  // finds nothing, only what waits for me, and the board beside an open ticket.
  // An empty Todo shows only while a ticket is being added to it, or where a fourth lane fits for its add button.
  const showTodo = target === 'todo' || laneRows('todo').length > 0 || quick.open || quick.failed.length > 0 || (canAdd && wide && !selectedID && !waitingOnly);
  // There an empty Needs you never shows, and the other empty lanes only beside an open ticket. On a computer an empty
  // Working stays while there are drafts, because a draft is dragged there.
  const shownLanes = [...(showTodo ? [todoGroup] : []), ...boardLanes.filter(group => (!clear || group.id !== 'attention') && ((!waitingOnly && !phone && !noMatches) || laneRows(group.id).length > 0 || (group.id === 'work' && (drag?.from === 'todo' || (!phone && !!draftsTray)))))];
  if (phone && needsYou) shownLanes.sort((a, b) => Number(b.id === 'attention') - Number(a.id === 'attention'));
  // The button that clears the filters goes away with them, so the focus moves to Filter, which stays.
  const clearFilters = () => { filterButton.current?.focus({ preventScroll: true }); setOwnerFilter('any'); setDueFilter('any'); setPriorityFilter('any'); setLabelFilter('any'); setQuery(''); };
  const board = <>
    {draftsTray}
    {failedRows.length > 0 && <section className="ticket-lane ticket-failed" data-lane="failed" aria-labelledby="lane-failed">
      {heading(failedGroup, failedRows.length)}
      <div className="ticket-stack">{cards(failedRows, 'failed', true)}</div>
    </section>}
    {clear && !hiddenNeedsYou && waiting > 0 && <p className="all-clear agent-waiting">{waiting} {waiting === 1 ? 'ticket is' : 'tickets are'} waiting for an agent</p>}
    {!morePages && !noMatches && !listError && (waitingOnly ? !waitingCount && !waiting : clear && !open.length) && <p className="all-clear">All clear<span className="visually-hidden">: nothing needs you</span></p>}
    {hiddenShown && <p className="all-clear hidden-needs-you">
      {hiddenNeedsYou} {hiddenWords} · hidden by filter
      <button type="button" className="secondary" onClick={clearFilters}>Show</button>
    </p>}
    <BoardLanes count={fullBoard ? 5 : shownLanes.length} attention={phone ? needsYou : 0} hidden={hiddenShown ? hiddenNeedsYou : 0}>
      {showBacklog && !narrow && backlog}
      {fullBoard ? <>{[todoGroup, ...boardLanes].map(lane)}{rowGroup(rowGroups[0])}</> : shownLanes.map(lane)}
    </BoardLanes>
    {!fullBoard && rowGroup(rowGroups[0])}
    {rowGroup(rowGroups[1])}
  </>;
  // A label being filtered on stays in the list after its last ticket drops it.
  const labelNames = boardLabels(threads);
  if (labelFilter.startsWith('is:') && !labelNames.some((name) => sameLabel(name, labelFilter.slice('is:'.length)))) labelNames.push(labelFilter.slice('is:'.length));
  const activeFilters = [
    ownerFilter === 'me' ? 'Owner: Me' : ownerFilter === 'none' ? 'No owner' : ownerFilter !== 'any' && `Owner: ${people.find(person => `id:${person.id}` === ownerFilter)?.name || ownerFilter.slice('id:'.length)}`,
    dueFilter !== 'any' && dueWords[dueFilter],
    priorityFilter === 'none' ? 'No priority' : priorityFilter !== 'any' && `${priorityName(priorityFilter as Priority)} priority`,
    labelFilter === 'none' ? 'No labels' : labelFilter !== 'any' && `Label: ${labelFilter.slice('is:'.length)}`,
    query.trim() && `“${query.trim()}”`,
  ].filter(Boolean);
  const filterWords = activeFilters.join(' · ');
  const filterToggle = { ref: filterButton, 'aria-expanded': filtersOpen, 'aria-controls': 'board-filters', onClick: () => {
    if (phone && !filtersOpen) window.scrollTo(0, 0);
    setFiltersOpen(!filtersOpen);
  } };
  const scopeSwitch = onScope && <div className="segments board-scope" role="group" aria-label="Which tickets to show">
    <button type="button" aria-pressed={scope === 'mine'} onClick={() => onScope('mine')}>Mine</button>
    <button type="button" aria-pressed={scope === 'project'} onClick={() => onScope('project')}>Everyone</button>
  </div>;
  const waitingToggle = hasWaited && <button type="button" ref={waitingButton} className={waitingCount ? 'waiting-toggle' : 'waiting-toggle is-zero'} aria-pressed={waitingOnly} aria-label={`Waiting for you: ${waitingCount}`} title="Waiting for you" onClick={(event) => { event.currentTarget.focus({ preventScroll: true }); setWaitingOnly(!waitingOnly); }}>
    <TurnFace turn={{ mine: true, owner: false, tone: 'accent' }}/>{waitingCount}
    {waitingOnly && <Icon name="check"/>}
  </button>;
  const jump = !waitingOnly && firstAnswer && firstAnswer !== visibleAnswer && <button type="button" className="answer-jump" onClick={() => onSelect(firstAnswer, 'answer')}>
    <span className="jump-short" aria-hidden="true">Needs you </span>{awaitingAnswer.length}<span className="jump-words"> {awaitingAnswer.length === 1 ? 'ticket needs' : 'tickets need'} you</span>
  </button>;
  // A late ticket count must not add a row above the setup steps on a phone.
  const belowSetup = phone && !onScope && setupNeeds(!queueBlocked, repositories ?? []).length > 0;
  const ticketTools = <>{hasBacklog && <button type="button" className="quiet backlog-toggle" ref={backlogButton}
    aria-expanded={!!showBacklog} data-drop={hovering ? 'over' : accepts ? 'accept' : undefined}
    onClick={() => toggleBacklog(!showBacklog)}>Backlog <span>{backlogRows.length}</span></button>}{scopeSwitch}{waitingToggle}{phone && jump}</>;
  // The first desktop tool can appear and disappear without shifting its right-aligned neighbours.
  const tools = <>
    {!phone && jump}
    <div className="board-waits">
      {phone && <IconButton icon="search" label="Search Factory" onClick={() => document.dispatchEvent(new Event('factory-search'))}/>}
      {(!phone || !filterWords) && <IconLink icon="digest" label="This week" href="#digest" />}
      <IconButton icon="refresh" label="Refresh" onClick={() => { setFiltersOpen(false); void onRefresh(); }}/>
      <span className={filterWords ? 'filter-on' : 'filter-off'}>
        <button type="button" className={filterWords ? 'secondary filter-button' : 'icon-action filter-button'} aria-label={filterWords ? `Filter: ${filterWords}` : 'Filter'} title={filterWords ? `Filter: ${filterWords}` : undefined} {...filterToggle}>
          <Icon name="filter"/>
          {filterWords && <span className="filter-label">{filterWords}</span>}
          {filterWords && <span className={phone && activeFilters.length === 1 ? 'filter-count single' : 'filter-count'}>{activeFilters.length}</span>}
          {!filterWords && !jump && <Tooltip label="Filter" />}
        </button>
        {filterWords && <IconButton icon="close" label="Clear filters" onClick={clearFilters}/>}
      </span>
    </div>
    <div className={phone ? 'board-tools is-line' : 'board-tools'}>{!belowSetup && ticketTools}</div>
    <RequestComposer me={me} labels={kanban || !threads.length ? labelNames : undefined} repositories={repositories} agents={agents} people={people} peopleLoaded={peopleLoaded} peopleError={peopleError} queueBlocked={queueBlocked} pending={pending !== null} onOpen={() => { if (scope === 'project') onScope?.('mine'); }} onCreate={create} onAddTicket={onAddTicket}/>
  </>;

  return <Page id="requests" title="Board" label={label} subtitle={subtitle} tools={tools} messages={<>
    {messages}
    {!noMatches && (waitingOnly || filtered || !!query.trim()) && morePages && <p className="muted board-owner-note" data-message="note">Filters only the tickets loaded so far.</p>}
    {noMatches && <p data-message="note">{noResults} <IconButton icon="close" label={filtered ? 'Clear all filters' : 'Clear search'} onClick={clearFilters} /></p>}
  </>}>
    {intro}
    {belowSetup && <div className="board-tools is-line">{ticketTools}</div>}
    <section ref={filters} id="board-filters" className="board-filters" aria-label="Filter and sort" hidden={!filtersOpen}>
      {phone && <div className="board-filter-actions">
        {filterWords && <IconLink icon="digest" label="This week" href="#digest" />}
        <button type="button" className="quiet" onClick={() => setFiltersOpen(false)}>Done</button>
      </div>}
      <div className="board-filter-fields">
        <span className="board-owner"><label htmlFor="board-owner-filter">Owner</label><Select listboxLabel="Owner" id="board-owner-filter" value={ownerFilter} onChange={(event) => setOwnerFilter(event.currentTarget.value)}><option value="any">Anyone</option><option value="me">Me</option><option value="none">No owner</option>{people.map((person) => <option key={person.id} value={`id:${person.id}`}>{person.name || person.id}</option>)}</Select></span>
        <span className="board-owner"><label htmlFor="board-due-filter">Due</label><Select listboxLabel="Due" id="board-due-filter" value={dueFilter} onChange={(event) => setDueFilter(event.currentTarget.value as DueFilter)}><option value="any">Any due date</option><option value="overdue">{dueWords.overdue}</option><option value="week">{dueWords.week}</option><option value="none">{dueWords.none}</option></Select></span>
        {kanban && <>
          <span className="board-owner"><label htmlFor="board-priority-filter">Priority</label><Select listboxLabel="Priority" id="board-priority-filter" value={priorityFilter} onChange={(event) => setPriorityFilter(event.currentTarget.value)}><option value="any">Any priority</option>{priorities.map(({ value, name }) => <option key={value} value={value}>{name}</option>)}<option value="none">No priority</option></Select></span>
          {(labelNames.length > 0 || labelFilter !== 'any') && <span className="board-owner"><label htmlFor="board-label-filter">Label</label><Select listboxLabel="Label" id="board-label-filter" value={labelFilter} onChange={(event) => setLabelFilter(event.currentTarget.value)}><option value="any">Any label</option><option value="none">No labels</option>{labelNames.map((name) => <option key={name} value={`is:${name}`}>{name}</option>)}</Select></span>}
        </>}
        <span className="board-owner"><label htmlFor="board-sort">Sort</label><Select listboxLabel="Sort" id="board-sort" value={sortOrder} onChange={(event) => setSortOrder(event.currentTarget.value as SortOrder)}><option value="newest">{kanban ? 'Manual' : 'Newest first'}</option><option value="due">Due date, soonest first</option>{kanban && <option value="priority">Priority, highest first</option>}</Select></span>
        <label className="board-search">Search tickets<input type="search" onKeyDown={event => { if (phone && event.key === 'Enter' && !event.nativeEvent.isComposing) setFiltersOpen(false); }} value={query} onChange={(event) => setQuery(event.target.value)} placeholder="Search by title"/></label>
      </div>
    </section>
    {draftsTray && queueBlocked && queueSetup}
    <div id="threads-title" className="owner-board">
      <div className="ticket-board" {...handlers}>
        {narrow && showBacklog && !selectedID && <Sheet open label="Backlog" className="assignee-sheet backlog-sheet" onClose={() => toggleBacklog(false)} returnFocus={() => backlogButton.current}>
          {backlog}
          <ToastSlot rank={2} />
        </Sheet>}
        {listError && <div className="board-error">{listError}</div>}
        {loading ? <>{draftsTray}{emptyState(false)}</> : threads.length || showBacklog || draftsTray || quick.failed.length || quick.open ? board : morePages ? null : emptyState(noMatches)}
      </div>
      {cardMenu && menuThread && <CardMenu thread={menuThread} canMark={editable(menuThread)}
        tools={{ submitter: !!onScope, asking, sending: asking !== null, onSelect: selectCard, onCheck: onAskCheck && checkCard }} view={cardMenu.view} onView={(view) => setCardMenu({ ...cardMenu, view })} moves={editable(menuThread) ? movesFor(menuThread) : []}
        onMove={(move) => moveCard(menuThread, cardMenu.thread, move)} assign={assign} returnFocus={() => openButton(menuThread.id)} onClose={closeCardMenu}/>}
      {footer}
    </div>
    {children}
  </Page>;
}

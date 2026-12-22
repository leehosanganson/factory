import { Select } from './select';
import { ThreadCard, threadLabel, threadLane, type BoardLane, type SelectCard, type Thread } from './thread-card';
import { useCallback, useContext, useEffect, useLayoutEffect, useRef, useState } from 'react';
import type { ReactNode } from 'react';
import { FolderProjectsContext, RepositoryField, repositoryLabel } from './repository-field';
import { AgentField, threadAgentLabel, type AgentChoice } from './agent-field';
import { loadDrafts, loadFolded, loadTrayOpen, saveDrafts, saveFolded, saveTrayOpen, type StoredDraft } from './draft-storage';
import { assignmentBlock, RequestComposer, type TicketRequest } from './request-composer';
import type { ThreadAssign } from './assignee-picker';
import type { Person } from './thread-owner';
import { compareDue, matchesDueFilter, type DueFilter } from './thread-due-date';
import { useNarrowScreen } from './phone-fold';
import { Icon, IconButton, Tooltip, type IconName } from './icons';
import { MenuButton, useLayer } from './layer';
import { phoneLayout } from './app-shell';
import { requestStatus, statuses, type StatusKey } from './status';
import { announce, useAnnounce } from './announcer';
import { Page } from './page';

export type ThreadRequest = { repository: string; task: string; agent?: string };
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

// A teammate never sees the owner's question, so skip those rows in the jump count.
const answerPending = (thread: Thread) => thread.status === 'needs_answer' && thread.mine !== false;
const attentionRank = (thread: Thread) => answerPending(thread) ? 0 : 1;
type Group = { id: BoardLane; word: string; icon: IconName; tone: string };
// Todo comes first while it holds tickets no one has started. Then come Needs you, Ready to review and Working (with
// drafts and queued requests). Failed requests sit above them as one full-width group; Done and Stopped are folding
// rows below them.
const todoGroup: Group = { id: 'todo', ...statuses.todo };
const boardLanes: Group[] = [
  { id: 'attention', ...statuses.needs_you },
  { id: 'finished', ...statuses.review },
  { id: 'work', ...statuses.working },
];
const failedGroup: Group = { id: 'failed', ...statuses.failed };
const rowGroups: Group[] = [
  { id: 'done', ...statuses.done },
  { id: 'stopped', ...statuses.stopped },
];
// laneStatus is the status each lane or row group names in its heading.
const laneStatus: Record<BoardLane, StatusKey> = { todo: 'todo', attention: 'needs_you', finished: 'review', work: 'working', failed: 'failed', done: 'done', stopped: 'stopped' };
const dueWords: Record<Exclude<DueFilter, 'any'>, string> = { overdue: 'Overdue', week: 'Due in the next 7 days', none: 'No due date' };

// news names the statuses worth a word when a request reaches them without the person doing anything.
const news: Partial<Record<StatusKey, string>> = { needs_you: 'needs you', failed: 'failed', review: 'is ready to review' };

// useBoardNews announces, once, each request that has newly come to need the person, failed or become ready to
// review since the last refresh. The first rows only set the baseline, and a request seen for the first time
// (a new page of history or a switched scope) is never news.
function useBoardNews(threads: Thread[]) {
  const seen = useRef<Map<string, StatusKey> | null>(null);
  useEffect(() => {
    const now = new Map(threads.map((thread) => [thread.id, requestStatus(thread).key]));
    const before = seen.current;
    if (!threads.length && !before) return;
    seen.current = new Map([...(before ?? []), ...now]);
    if (!before) return;
    for (const thread of threads) {
      const status = now.get(thread.id)!;
      const was = before.get(thread.id);
      // Only the owner hears that a request needs them; a teammate cannot answer it.
      if (!was || was === status || !news[status] || (status === 'needs_you' && thread.mine === false)) continue;
      announce(`${threadLabel(thread)} ${news[status]}`);
    }
  }, [threads]);
}

export function ThreadBoard({ count, subtitle, messages, intro, label, footer, children, threads, emptyState, listError, onRefresh, selectedID, onSelect, onQueue, onAddTicket, onAskCheck, onRestart, queueBlocked = false, queueSetup = null, repositories, agents, scope = 'mine', onScope, people = [], morePages = false, assign }: {
  // count and subtitle sit beside and under the page title; messages are the page's own notices.
  count?: ReactNode;
  subtitle?: ReactNode;
  messages?: ReactNode;
  // intro opens the page body above the board; label names the page region; footer closes the board (paging and the
  // request peek); children follow the board.
  intro?: ReactNode;
  label: string;
  footer?: ReactNode;
  children?: ReactNode;
  threads: Thread[];
  emptyState?: ReactNode;
  listError?: ReactNode;
  onRefresh: () => void;
  selectedID?: string;
  onSelect: SelectCard;
  onQueue: (request: ThreadRequest, key: string, goalID?: string) => Promise<void>;
  // onAddTicket adds a ticket that no agent works on yet; it rejects with a message to show in the composer.
  onAddTicket: (ticket: TicketRequest, key: string, goalID?: string) => Promise<void>;
  // onAskCheck sends the request page's check follow-up for a finished card; it rejects with a message to show on the card.
  onAskCheck?: (id: string) => Promise<void>;
  // onRestart sends a stopped card's latest task again (the request page's Start again); it rejects with a message to show on the card.
  onRestart?: (id: string) => Promise<void>;
  queueBlocked?: boolean;
  // queueSetup is shown above the drafts while queueBlocked is set; it says how to finish AI model setup.
  queueSetup?: ReactNode;
  repositories?: string[];
  agents?: AgentChoice[];
  // scope is which requests the board lists; onScope is set only for submitters, who can switch it.
  scope?: 'mine' | 'project';
  onScope?: (scope: 'mine' | 'project') => void;
  // people fills the owner filter; morePages is true when older requests exist beyond the loaded rows.
  people?: Person[];
  morePages?: boolean;
  // assign lets a card's Assignee picker save a pick; without it cards show the assignee only.
  assign?: ThreadAssign;
}) {
  const folders = useContext(FolderProjectsContext);
  const [drafts, setDrafts] = useState<Draft[]>(loadDrafts);
  const [trayOpen, setTrayOpen] = useState(loadTrayOpen);
  useEffect(() => saveDrafts(drafts), [drafts]);
  const phone = useNarrowScreen(phoneLayout);
  const tiny = useNarrowScreen('(width < 354px)');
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
    function outside(event: PointerEvent) {
      const node = event.target as Node;
      if (!filters.current?.contains(node) && !filterButton.current?.contains(node)) setFiltersOpen(false);
    }
    document.addEventListener('pointerdown', outside, true);
    return () => document.removeEventListener('pointerdown', outside, true);
  }, [filtersOpen]);
  const [folded, setFolded] = useState(loadFolded);
  function fold(id: BoardLane, close: boolean) {
    const next = close ? [...folded, id] : folded.filter((item) => item !== id);
    saveFolded(next);
    setFolded(next);
  }
  const [query, setQuery] = useState('');
  const [ownerFilter, setOwnerFilter] = useState('any');
  // sortOrder 'newest' keeps the server's order, newest first; 'due' puts the soonest due date first.
  const [sortOrder, setSortOrder] = useState<'newest' | 'due'>('newest');
  const [dueFilter, setDueFilter] = useState<DueFilter>('any');
  const editReturn = useRef<string | null>(null);
  const moreButtons = useRef(new Map<string, HTMLElement>());
  const editField = useRef<HTMLTextAreaElement | null>(null);
  const [editing, setEditing] = useState<string | null>(null);
  const [editTask, setEditTask] = useState('');
  const [editRepository, setEditRepository] = useState('');
  const [editAgent, setEditAgent] = useState('');
  const [pending, setPending] = useState<string | null>(null);
  const [dragging, setDragging] = useState<string | null>(null);
  const [overWork, setOverWork] = useState(false);
  // asking and restarting name the card whose check or Start again is being sent; one card action is sent at a time.
  const [asking, setAsking] = useState<string | null>(null);
  const [restarting, setRestarting] = useState<string | null>(null);
  const [cardErrors, setCardErrors] = useState<Record<string, string>>({});
  const inFlight = useRef(false);
  const draggedKey = useRef<string | null>(null);
  const ticketButtons = useRef(new Map<string, HTMLButtonElement>());
  const detachedFocus = useRef<{ id: string; button: HTMLButtonElement } | null>(null);

  const registerTicket = useCallback((button: HTMLButtonElement | null) => {
    if (!button) return;
    const id = button.dataset.threadId!;
    ticketButtons.current.set(id, button);
    return () => {
      // A lane change unmounts the old button. Capture focus before React removes it.
      if (button.ownerDocument.activeElement === button) detachedFocus.current = { id, button };
      ticketButtons.current.delete(id);
    };
  }, []);

  useLayoutEffect(() => {
    const previous = detachedFocus.current;
    detachedFocus.current = null;
    if (!previous || previous.button.isConnected) return;
    const doc = previous.button.ownerDocument;
    if (doc.activeElement === doc.body) ticketButtons.current.get(previous.id)?.focus({ preventScroll: true });
  }, [threads]);

  useLayoutEffect(() => {
    if (editing) editField.current?.focus();
    else if (editReturn.current) {
      moreButtons.current.get(editReturn.current)?.querySelector('button')?.focus({ preventScroll: true });
      editReturn.current = null;
    }
  }, [editing]);

  function create(draft: Draft, assign: boolean) {
    setDrafts((rows) => [...rows, draft]);
    if (assign) void queue(draft);
  }

  function blocked(draft: Draft) {
    return assignmentBlock({ repositories, agents, queueBlocked }, draft.request.repository, draft.request.agent);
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
      setDrafts((rows) => rows.filter((row) => row.key !== key));
    } catch (error) {
      setTrayOpen(true);
      setDrafts((rows) => rows.map((row) => row.key === key ? { ...row, error: (error as Error).message } : row));
      announce(`${(error as Error).message} You can retry with Send.`, 'assertive');
    } finally {
      inFlight.current = false;
      setPending(null);
    }
  }

  // cardFollowup sends a card's follow-up without opening the request. A refusal shows on the card and is read at once.
  async function cardFollowup(id: string, send: ((id: string) => Promise<void>) | undefined, setBusy: (id: string | null) => void) {
    if (!send || asking !== null || restarting !== null) return;
    setBusy(id);
    setCardErrors((rows) => { const next = { ...rows }; delete next[id]; return next; });
    try {
      await send(id);
      // The card moves to Working; focusing its open button lets the lane-change handling keep keyboard focus on the card.
      ticketButtons.current.get(id)?.focus({ preventScroll: true });
    } catch (error) {
      setCardErrors((rows) => ({ ...rows, [id]: (error as Error).message }));
      announce((error as Error).message, 'assertive');
    } finally {
      setBusy(null);
    }
  }

  const awaitingAnswer = threads.filter(answerPending);
  const noMatches = query.trim() !== '' && !threads.some((thread) => matchesThreadQuery(thread, query));
  useAnnounce(noMatches && 'No matching requests');
  useBoardNews(threads);

  const draftsTray = scope === 'mine' && drafts.length > 0 && <details className="drafts-tray" open={trayOpen}>
    <summary title="Kept in this tab until you send, discard or sign out." onClick={event => {
      // Persist before a reload can interrupt the browser's deferred toggle event.
      event.preventDefault();
      saveTrayOpen(!trayOpen);
      setTrayOpen(!trayOpen);
    }}>Drafts ({drafts.length})</summary>
    <section aria-label="Drafts">
      <div className="ticket-stack">
      {drafts.map((draft) => {
        const reason = blocked(draft);
        return <article className={`ticket draft-ticket${dragging === draft.key ? ' is-dragging' : ''}`} key={draft.key}
        draggable={!reason && pending === null && editing === null} onDragStart={(event) => {
          if (inFlight.current) { event.preventDefault(); return; }
          draggedKey.current = draft.key;
          event.dataTransfer.effectAllowed = 'move';
          event.dataTransfer.setData('application/x-factory-draft', draft.key);
          setDragging(draft.key);
        }} onDragEnd={endDrag}>
        <div className="ticket-label"><span className="ticket-state" role="img" aria-label="Draft, not sent yet" title="Draft, not sent yet"><Icon name="edit"/></span><span className="drag-grip" aria-hidden="true"/></div>
        {editing === draft.key ? <form className="draft-form" onSubmit={(event) => {
          event.preventDefault();
          if (!editTask.trim() || !editRepository.trim()) return;
          const changed = editTask !== draft.request.task || editRepository.trim() !== draft.request.repository || editAgent !== (draft.request.agent ?? '');
          const request: ThreadRequest = { repository: editRepository.trim(), task: editTask, ...(editAgent ? { agent: editAgent } : {}) };
          setDrafts((rows) => rows.map((row) => row.key === draft.key ? { key: row.key, requestKey: changed ? crypto.randomUUID() : row.requestKey, request, goalID: request.repository === row.request.repository ? row.goalID : undefined, error: changed ? undefined : row.error } : row));
          setEditing(null);
        }}>
          <RepositoryField id={`edit-repo-${draft.key}`} label="Edit project" repositories={repositories} value={editRepository} onChange={setEditRepository}/>
          <AgentField id={`edit-agent-${draft.key}`} agents={agents} value={editAgent} onChange={setEditAgent}/>
          <label htmlFor={`edit-task-${draft.key}`}>Edit specification</label>
          <textarea ref={editField} id={`edit-task-${draft.key}`} value={editTask} rows={8} maxLength={262144} required onChange={(event) => setEditTask(event.target.value)}/>
          {draft.error && <p className="muted">A previous request may already have started work. Changing this specification creates a new request; it does not cancel earlier work.</p>}
          <button type="submit"><Icon name="save" />Save changes</button><button type="button" className="secondary" onClick={() => setEditing(null)}>Cancel edit</button>
        </form> : <p className="draft-task">{draft.request.task}</p>}
        <span className="ticket-meta">Project: {repositoryLabel(draft.request.repository, folders)}</span>
        {draft.request.agent && <span className="ticket-meta">Assign to: {agents?.find((agent) => agent.name === draft.request.agent)?.label ?? draft.request.agent}</span>}
        {draft.error && <p className="draft-error" data-message="error">{draft.error} You can retry with Send.</p>}
        {editing !== draft.key && <div className="ticket-actions">
          <button type="button" aria-disabled={pending !== null || !!reason} disabled={!!reason} aria-describedby={reason ? `queue-blocked-${draft.key}` : undefined} onClick={() => void queue(draft)}>{pending === draft.key ? 'Sending…' : 'Send'}</button>
          {reason && <p className="muted disabled-reason" id={`queue-blocked-${draft.key}`}>{reason}</p>}
          <span className="draft-more-slot" ref={(element) => { if (element) moreButtons.current.set(draft.key, element); else moreButtons.current.delete(draft.key); }}>
            <MenuButton label="More" className="draft-more" menuClassName="draft-options">
              <IconButton icon="edit" label="Edit" disabled={pending !== null} onClick={() => { editReturn.current = draft.key; setEditing(draft.key); setEditTask(draft.request.task); setEditRepository(draft.request.repository); setEditAgent(draft.request.agent ?? ''); }} />
              <IconButton icon="trash" label="Discard" disabled={pending === draft.key} onClick={() => setDrafts((rows) => rows.filter((row) => row.key !== draft.key))} />
            </MenuButton>
          </span>
        </div>}
        </article>;
      })}
      </div>
    </section>
  </details>;
  const visible = threads.filter(thread => matchesThreadQuery(thread, query) && matchesOwnerFilter(thread, ownerFilter) && matchesDueFilter(thread.due_date, thread.status === 'done', dueFilter));
  const showProject = new Set(threads.map(thread => thread.project).filter(Boolean)).size > 1;
  const firstAnswer = awaitingAnswer[0]?.id;
  const [visibleAnswer, setVisibleAnswer] = useState<string>();
  useEffect(() => {
    const button = firstAnswer && ticketButtons.current.get(firstAnswer);
    if (!button || button !== document.querySelector('[data-lane="attention"] .ticket-open')) {
      setVisibleAnswer(undefined);
      return;
    }
    const observer = new IntersectionObserver(([entry]) => setVisibleAnswer(entry.isIntersecting ? firstAnswer : undefined));
    observer.observe(button);
    return () => observer.disconnect();
  }, [firstAnswer, threads, query, ownerFilter, dueFilter, sortOrder]);
  const laneRows = (id: BoardLane) => visible.filter(thread => threadLane(thread) === id).sort((a, b) => {
    const priority = id === 'attention' ? attentionRank(a) - attentionRank(b) : 0;
    return priority || (sortOrder === 'due' ? compareDue(a.due_date, b.due_date) : 0);
  });
  // Each lane or row group names its status, so its cards leave out that chip.
  const cards = (rows: Thread[], group: BoardLane) => rows.map((thread) => <ThreadCard key={thread.id} thread={thread} selected={selectedID === thread.id}
    registerTicket={registerTicket} onSelect={onSelect} onCheck={onAskCheck && ((id) => void cardFollowup(id, onAskCheck, setAsking))} asking={asking}
    onRestart={onRestart && ((id) => void cardFollowup(id, onRestart, setRestarting))} restarting={restarting} error={cardErrors[thread.id]}
    showProject={showProject} submitter={!!onScope} agentLabel={threadAgentLabel(agents, thread)} assign={assign} laneStatus={laneStatus[group]}/>);
  const heading = ({ id, word, icon, tone }: Group, count: number) => <div className="lane-heading" data-tone={tone}>
    <Icon name={icon}/><h2 id={`lane-${id}`}>{word}</h2><span className="lane-count">{count}</span>
  </div>;
  const lane = (group: Group) => {
    const rows = laneRows(group.id);
    const work = group.id === 'work';
    return <section className="ticket-lane" data-lane={group.id} key={group.id} aria-labelledby={`lane-${group.id}`}>
      {heading(group, rows.length)}
      {work && draftsTray}
      {work && draftsTray && (!rows.length || dragging) && <div role="region" aria-label="Working drop zone" className={`work-drop${dragging ? ' is-ready' : ''}${overWork ? ' is-over' : ''}`}
        onDragOver={(event) => {
          if (!draggedKey.current || inFlight.current) return;
          event.preventDefault();
          event.dataTransfer.dropEffect = 'move';
          setOverWork(true);
        }} onDragLeave={() => setOverWork(false)} onDrop={(event) => {
          if (!draggedKey.current || inFlight.current || event.dataTransfer.getData('application/x-factory-draft') !== draggedKey.current) return;
          event.preventDefault();
          void queue(drafts.find((draft) => draft.key === draggedKey.current));
        }}>
        <span aria-hidden="true">+</span> Drag a draft here, or press Send on its card, to send it
      </div>}
      <div className="ticket-stack">
        {cards(rows, group.id)}
      </div>
    </section>;
  };
  // Done and Stopped are rows below the lanes; each folds away, and the choice lasts for this tab.
  const rowGroup = (group: Group) => {
    const rows = laneRows(group.id);
    if (!rows.length) return null;
    const open = !folded.includes(group.id);
    return <section className="ticket-rows" data-lane={group.id} key={group.id} aria-labelledby={`lane-${group.id}`}>
      <h2 className="lane-heading" data-tone={group.tone}>
        <button type="button" className="rows-toggle" aria-expanded={open} aria-controls={`rows-${group.id}`} onClick={() => fold(group.id, open)}>
          <Icon name={group.icon}/><span id={`lane-${group.id}`}>{group.word}</span><span className="lane-count">{rows.length}</span><Icon name="next"/>
        </button>
      </h2>
      {open && <div className="ticket-stack" id={`rows-${group.id}`}>{cards(rows, group.id)}</div>}
    </section>;
  };
  const failedRows = laneRows('failed');
  // All clear is about every loaded request, not just the ones the filter shows: a filter never hides that
  // something needs the person. When it does hide such requests, the Needs you slot says so and offers to show them.
  const needsYou = laneRows('attention').length;
  const hiddenNeedsYou = threads.filter(thread => threadLane(thread) === 'attention').length - needsYou;
  const clear = !needsYou;
  // Work that waits for an unavailable agent is not all clear, although no lane needs the person.
  const waiting = threads.filter(thread => thread.waiting).length;
  const shownLanes = [...(laneRows('todo').length ? [todoGroup] : []), ...boardLanes.filter(group => !clear || group.id !== 'attention')];
  const clearFilters = () => { setOwnerFilter('any'); setDueFilter('any'); setQuery(''); };
  const board = <>
    {failedRows.length > 0 && <section className="ticket-lane ticket-failed" data-lane="failed" aria-labelledby="lane-failed">
      {heading(failedGroup, failedRows.length)}
      <div className="ticket-stack">{cards(failedRows, 'failed')}</div>
    </section>}
    {clear && !hiddenNeedsYou && waiting > 0 && <p className="all-clear agent-waiting"><Icon name={statuses.queued.icon}/>{waiting} {waiting === 1 ? 'request is' : 'requests are'} waiting for an agent</p>}
    {clear && !hiddenNeedsYou && !waiting && <p className="all-clear"><Icon name="checkCircle"/>All clear<span className="visually-hidden">: nothing needs you</span></p>}
    {clear && hiddenNeedsYou > 0 && <p className="all-clear hidden-needs-you">
      <Icon name={statuses.needs_you.icon}/>{hiddenNeedsYou} {hiddenNeedsYou === 1 ? 'needs' : 'need'} you · hidden by filter
      <button type="button" className="secondary" onClick={clearFilters}>Show</button>
    </p>}
    <div className="ticket-lanes" data-count={shownLanes.length}>{shownLanes.map(lane)}</div>
    {rowGroups.map(rowGroup)}
  </>;
  const activeFilters = [
    ownerFilter === 'me' ? 'Owner: Me' : ownerFilter === 'none' ? 'No owner' : ownerFilter !== 'any' && `Owner: ${people.find(person => `id:${person.id}` === ownerFilter)?.name || ownerFilter.slice('id:'.length)}`,
    dueFilter !== 'any' && dueWords[dueFilter],
    query.trim() && `“${query.trim()}”`,
  ].filter(Boolean);
  const filterWords = activeFilters.join(' · ');
  const filterToggle = { ref: filterButton, 'aria-expanded': filtersOpen, 'aria-controls': 'board-filters', onClick: () => setFiltersOpen(!filtersOpen) };
  // The Mine and Everyone switch leads the title row's tools at every width. On a phone it shows the short word
  // Everyone, so it fits beside the title; the whole name stays in the button's accessible name.
  const scopeSwitch = onScope && <div className="board-scope" role="group" aria-label="Which requests to show">
    <button type="button" aria-pressed={scope === 'mine'} onClick={() => onScope('mine')}>Mine</button>
    <button type="button" aria-pressed={scope === 'project'} onClick={() => onScope('project')}>Everyone<span className="scope-words"> on this project</span></button>
  </div>;
  // On a phone the short words Needs you and the count show; the whole sentence stays in the button's name.
  const jump = firstAnswer && firstAnswer !== visibleAnswer && <button type="button" className="answer-jump" onClick={() => onSelect(firstAnswer, 'answer')}>
    <Icon name="question"/><span className="jump-short" aria-hidden="true">Needs you </span>{awaitingAnswer.length}<span className="jump-words"> {awaitingAnswer.length === 1 ? 'request needs' : 'requests need'} you</span>
  </button>;
  // When the tools do not fit beside the title on a phone (the Needs you jump, an active filter, or a very narrow
  // screen), the jump stays beside the title and the rest make one left-aligned line under it. The page source
  // follows that reading order, so the tab order matches. The slots keep their places, so nothing remounts.
  const line = phone && (Boolean(jump) || Boolean(filterWords) || tiny);
  const tools = <>
    {line && jump}
    <div className={line ? 'board-tools is-line' : 'board-tools'}>
      {scopeSwitch}
      {!line && jump}
      <IconButton icon="refresh" label="Refresh" onClick={onRefresh} />
      <span className={filterWords ? 'filter-on' : 'filter-off'}>
        <button type="button" className="secondary filter-button" aria-label={filterWords ? `Filter: ${filterWords}` : 'Filter'} title={filterWords ? `Filter: ${filterWords}` : undefined} {...filterToggle}>
          <Icon name="filter"/><span className="filter-label">{filterWords || 'Filter'}</span>
          {/* On a phone's tools line a single filter leaves out its count, so the words keep that room. */}
          {filterWords && (!line || activeFilters.length > 1) && <span className="filter-count">{activeFilters.length}</span>}
          {phone && !filterWords && <Tooltip label="Filter" />}
        </button>
        {filterWords && <IconButton icon="close" label="Clear filters" onClick={clearFilters}/>}
      </span>
    </div>
    <RequestComposer repositories={repositories} agents={agents} people={people} queueBlocked={queueBlocked} pending={pending !== null} onOpen={() => { if (scope === 'project') onScope?.('mine'); }} onCreate={create} onAddTicket={onAddTicket}/>
  </>;

  return <Page id="requests" title="Requests" label={label} count={count} subtitle={subtitle} tools={tools} messages={<>
    {messages}
    {(ownerFilter !== 'any' || dueFilter !== 'any') && morePages && <p className="muted board-owner-note" data-message="note">Filters only the requests loaded so far.</p>}
    {noMatches && <p data-message="note">No matching requests in the loaded history. <IconButton icon="close" label="Clear search" onClick={() => setQuery('')} /></p>}
  </>}>
    {intro}
    <section ref={filters} id="board-filters" className="board-filters" aria-label="Filter and sort" hidden={!filtersOpen}>
      <div className="board-filter-fields">
        <span className="board-owner"><label htmlFor="board-owner-filter">Owner</label><Select listboxLabel="Owner" id="board-owner-filter" value={ownerFilter} onChange={(event) => setOwnerFilter(event.currentTarget.value)}><option value="any">Anyone</option><option value="me">Me</option><option value="none">No owner</option>{people.map((person) => <option key={person.id} value={`id:${person.id}`}>{person.name || person.id}</option>)}</Select></span>
        <span className="board-owner"><label htmlFor="board-due-filter">Due</label><Select listboxLabel="Due" id="board-due-filter" value={dueFilter} onChange={(event) => setDueFilter(event.currentTarget.value as DueFilter)}><option value="any">Any due date</option><option value="overdue">{dueWords.overdue}</option><option value="week">{dueWords.week}</option><option value="none">{dueWords.none}</option></Select></span>
        <span className="board-owner"><label htmlFor="board-sort">Sort</label><Select listboxLabel="Sort" id="board-sort" value={sortOrder} onChange={(event) => setSortOrder(event.currentTarget.value as 'newest' | 'due')}><option value="newest">Newest first</option><option value="due">Due date, soonest first</option></Select></span>
        <label className="board-search">Search requests<input type="search" value={query} onChange={(event) => setQuery(event.target.value)} placeholder="Search by title"/></label>
      </div>
    </section>
    {draftsTray && queueBlocked && queueSetup}
    <div id="threads-title" className="owner-board">
      <div className="ticket-board">
        {listError}
        {threads.length || draftsTray ? board : emptyState}
      </div>
      {footer}
    </div>
    {children}
  </Page>;
}

import { useChangeRequest } from './change-request';
import { useCallback, useContext, useEffect, useLayoutEffect, useRef, useState } from 'react';
import type { FormEvent, ReactNode } from 'react';
import { FolderProjectsContext, RepositoryField, repositoryLabel } from './repository-field';
import { AgentField, type AgentChoice } from './agent-field';
import { loadCompose, loadDrafts, saveCompose, saveDrafts } from './draft-storage';
import { StartFromTemplate } from './request-templates';
import { ResultDestination } from './result-destination';
import { GoalSelect } from './goals';
import { setupBlockedReason } from './draft-setup';
import { ownerWords, type Person } from './thread-owner';
import { DueLine, compareDue, matchesDueFilter, type DueFilter } from './thread-due-date';
import { PhoneFold, useNarrowScreen } from './phone-fold';

// mine is false for a teammate's request in the project listing; those rows are read-only and carry the project alias.
export type Thread = { id: string; title?: string; status: string; stopping?: boolean; queued?: boolean; check?: string; check_count?: number; created_at: string; updated_at: string; completed_at?: string; mine?: boolean; project?: string; pull_request?: { url: string; number: number }; delivery?: 'folder' | 'download'; owner?: string; owner_name?: string; owner_mine?: boolean; due_date?: string };
export type ThreadRequest = { repository: string; task: string; agent?: string };
// goalID is attached after the request is queued; it is never part of the create body.
type Draft = { key: string; requestKey: string; request: ThreadRequest; goalID?: string; error?: string };

// threadLabel is the card text: the owner-visible title, or the day the request was made when no title is visible.
export function threadLabel(thread: Pick<Thread, 'title' | 'created_at'>) {
  return thread.title || `Request from ${new Date(thread.created_at).toLocaleString()}`;
}

function matchesThreadQuery(thread: Thread, query: string) {
  const needle = query.trim().toLowerCase();
  return !needle || thread.id.toLowerCase().includes(needle) || (thread.title ?? '').toLowerCase().includes(needle);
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
// checkWarned marks a finished request whose check warning the board shows in the warning tone. A clean pass is not a warning.
const checkWarned = (thread: Pick<Thread, 'status' | 'check'>) => thread.status === 'done' && !!thread.check && thread.check !== passedCheck;
// checkPassed marks a finished request whose checks all passed; the board shows it in the calm success tone.
const checkPassed = (thread: Pick<Thread, 'status' | 'check'>) => thread.status === 'done' && thread.check === passedCheck;
// canAskCheck matches the request page's check button: the owner's own open request whose finished work was not checked or did not pass.
const canAskCheck = (thread: Thread) => checkWarned(thread) && thread.mine !== false && !thread.completed_at;

// laneHolds reports whether a lane shows requests with this status. Needs attention also holds requests that need the owner's answer.
// answerPending is the owner's question. A teammate never sees one, so the badge and the answer-first sort skip teammate rows.
// matchesOwnerFilter keeps the rows for the owner filter: any, me, none, or id:<person> for one person.
function matchesOwnerFilter(thread: Thread, filter: string) {
  if (filter === 'any') return true;
  if (filter === 'me') return thread.owner_mine === true;
  if (filter === 'none') return !thread.owner;
  return thread.owner === filter.slice('id:'.length);
}

const answerPending = (thread: Thread) => thread.status === 'needs_answer' && thread.mine !== false;
const laneHolds = (laneStatus: string | null, status: string) => laneStatus === 'need_attention' ? status === 'need_attention' || status === 'needs_answer' : laneStatus === status;

// CardDelivery says where a finished request's newest change went, like the request page's delivery line. The
// server sends the pull request and the delivery to the owner only, so a teammate's card shows neither.
function CardDelivery({ thread }: { thread: Thread }) {
  const cr = useChangeRequest();
  if (thread.pull_request && /^https:\/\//.test(thread.pull_request.url)) return <a className="ticket-pr-link" href={thread.pull_request.url} target="_blank" rel="noreferrer noopener">{cr.label(thread.pull_request.number)}</a>;
  if (thread.delivery === 'folder') return <span className="ticket-meta ticket-delivery">Saved in your projects folder</span>;
  if (thread.delivery === 'download') return <span className="ticket-meta ticket-delivery">Ready to download</span>;
  return null;
}

const submittedLanes = [
  { id: 'work', title: 'Work', status: 'in_progress', description: 'Being worked on now.' },
  { id: 'attention', title: 'Needs attention', status: 'need_attention', description: 'Needs you: answer a question or check a problem.' },
  { id: 'finished', title: 'Finished', status: 'done', description: 'Finished. Check the result before you use it.' },
  { id: 'unknown', title: 'Unclassified', status: null, description: 'The server returned a status this board does not recognize.' },
] as const;
// phoneLanes puts Needs attention first, so on a phone the most urgent cards are above the fold.
const phoneLanes = [...submittedLanes.filter((lane) => lane.id === 'attention'), ...submittedLanes.filter((lane) => lane.id !== 'attention')];

export function ThreadBoard({ threads, selectedID, onSelect, onQueue, onAskCheck, queueBlocked = false, queueSetup = null, repositories, agents, scope = 'mine', onScope, people = [], morePages = false }: {
  threads: Thread[];
  selectedID?: string;
  onSelect: (id: string) => void;
  onQueue: (request: ThreadRequest, key: string, goalID?: string) => Promise<void>;
  // onAskCheck sends the request page's check follow-up for a finished card; it rejects with a message to show on the card.
  onAskCheck?: (id: string) => Promise<void>;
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
}) {
  const folders = useContext(FolderProjectsContext);
  const [drafts, setDrafts] = useState<Draft[]>(loadDrafts);
  const [composeTask, setComposeTask] = useState(loadCompose);
  const [composeRepository, setComposeRepository] = useState(repositories?.length === 1 ? repositories[0] : '');
  const [composeGoal, setComposeGoal] = useState('');
  useEffect(() => saveDrafts(drafts), [drafts]);
  const [query, setQuery] = useState('');
  const [ownerFilter, setOwnerFilter] = useState('any');
  // sortOrder 'newest' keeps the server's order, newest first; 'due' puts the soonest due date first.
  const [sortOrder, setSortOrder] = useState<'newest' | 'due'>('newest');
  const [dueFilter, setDueFilter] = useState<DueFilter>('any');
  const editReturn = useRef<string | null>(null);
  const editButtons = useRef(new Map<string, HTMLButtonElement>());
  const editField = useRef<HTMLTextAreaElement | null>(null);
  const composeField = useRef<HTMLTextAreaElement | null>(null);
  const narrow = useNarrowScreen();
  const [editing, setEditing] = useState<string | null>(null);
  const [editTask, setEditTask] = useState('');
  const [editRepository, setEditRepository] = useState('');
  const [editAgent, setEditAgent] = useState('');
  const [pending, setPending] = useState<string | null>(null);
  const [dragging, setDragging] = useState<string | null>(null);
  const [overWork, setOverWork] = useState(false);
  const [asking, setAsking] = useState<string | null>(null);
  const [askErrors, setAskErrors] = useState<Record<string, string>>({});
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
      editButtons.current.get(editReturn.current)?.focus({ preventScroll: true });
      editReturn.current = null;
    }
  }, [editing]);

  function addDraft(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const form = new FormData(event.currentTarget);
    const repository = String(form.get('repository') || '').trim();
    const task = String(form.get('task') || '');
    const agent = String(form.get('agent') || '');
    if (!repository || !task.trim()) return;
    const draft = { key: crypto.randomUUID(), requestKey: crypto.randomUUID(), request: { repository, task, ...(agent ? { agent } : {}) }, goalID: composeGoal || undefined };
    setDrafts((rows) => [...rows, draft]);
    setComposeTask('');
    saveCompose('');
    event.currentTarget.reset();
  }

  function endDrag() {
    draggedKey.current = null;
    setDragging(null);
    setOverWork(false);
  }

  async function queue(key: string) {
    const draft = drafts.find((item) => item.key === key);
    if (!draft || inFlight.current) return;
    inFlight.current = true;
    endDrag();
    setPending(key);
    setDrafts((rows) => rows.map((row) => row.key === key ? { ...row, error: undefined } : row));
    try {
      await onQueue(draft.request, draft.requestKey, draft.goalID);
      setDrafts((rows) => rows.filter((row) => row.key !== key));
    } catch (error) {
      setDrafts((rows) => rows.map((row) => row.key === key ? { ...row, error: (error as Error).message } : row));
    } finally {
      inFlight.current = false;
      setPending(null);
    }
  }

  async function askCheck(id: string) {
    if (!onAskCheck || asking !== null) return;
    setAsking(id);
    setAskErrors((rows) => { const next = { ...rows }; delete next[id]; return next; });
    try {
      await onAskCheck(id);
      // The card moves to Work; focusing its open button lets the lane-change handling keep keyboard focus on the card.
      ticketButtons.current.get(id)?.focus({ preventScroll: true });
    } catch (error) {
      setAskErrors((rows) => ({ ...rows, [id]: (error as Error).message }));
    } finally {
      setAsking(null);
    }
  }

  const awaitingAnswer = threads.filter(answerPending);
  const noMatches = query.trim() !== '' && !threads.some((thread) => matchesThreadQuery(thread, query));

  const draftsLane = scope !== 'project' && <section className="ticket-lane" data-lane="drafts" key="drafts" aria-labelledby="lane-drafts">
    <div className="lane-heading"><h3 id="lane-drafts">Drafts</h3><span className="lane-count">{drafts.length}</span></div>
    <p className="lane-caption">Kept in this tab until you send or discard them, so a reload keeps them. Signing out clears them. Nothing starts until you send a draft.</p>
    <form className="draft-form" onSubmit={addDraft} aria-label="New draft" autoComplete="off">
      <RepositoryField id="draft-repository" label="Project" repositories={repositories} onChange={(value) => { setComposeRepository(value); setComposeGoal(''); }}/>
      <ResultDestination/>
      <GoalSelect id="draft-goal" repository={composeRepository} value={composeGoal} onChange={setComposeGoal} hideWhenEmpty help="Optional. Adds this request to a goal so you can track it with others."/>
      <StartFromTemplate id="draft-template"/>
      <AgentField id="draft-agent" agents={agents}/>
      <label htmlFor="draft-task">Task</label>
      <textarea ref={composeField} id="draft-task" name="task" rows={3} maxLength={262144} required value={composeTask} onChange={(event) => { setComposeTask(event.currentTarget.value); saveCompose(event.currentTarget.value); event.currentTarget.setCustomValidity(event.currentTarget.value.trim() ? '' : 'Enter a task.'); }}/>
      <button className="secondary" type="submit">Add draft</button>
    </form>
    <div className="ticket-stack">
      {drafts.map((draft) => <article className={`ticket draft-ticket${dragging === draft.key ? ' is-dragging' : ''}`} key={draft.key}
        draggable={pending === null && editing === null} onDragStart={(event) => {
          if (inFlight.current) { event.preventDefault(); return; }
          draggedKey.current = draft.key;
          event.dataTransfer.effectAllowed = 'move';
          event.dataTransfer.setData('application/x-factory-draft', draft.key);
          setDragging(draft.key);
        }} onDragEnd={endDrag}>
        <div className="ticket-label"><span>Draft, not sent yet</span><span className="drag-grip" aria-hidden="true"/></div>
        {editing === draft.key ? <form className="draft-form" onSubmit={(event) => {
          event.preventDefault();
          if (!editTask.trim() || !editRepository.trim()) return;
          const changed = editTask !== draft.request.task || editRepository.trim() !== draft.request.repository || editAgent !== (draft.request.agent ?? '');
          const request: ThreadRequest = { repository: editRepository.trim(), task: editTask, ...(editAgent ? { agent: editAgent } : {}) };
          setDrafts((rows) => rows.map((row) => row.key === draft.key ? { key: row.key, requestKey: changed ? crypto.randomUUID() : row.requestKey, request, error: changed ? undefined : row.error } : row));
          setEditing(null);
        }}>
          <RepositoryField id={`edit-repo-${draft.key}`} label="Edit project" repositories={repositories} value={editRepository} onChange={setEditRepository}/>
          <AgentField id={`edit-agent-${draft.key}`} agents={agents} value={editAgent} onChange={setEditAgent}/>
          <label htmlFor={`edit-task-${draft.key}`}>Edit specification</label>
          <textarea ref={editField} id={`edit-task-${draft.key}`} value={editTask} rows={8} maxLength={262144} required onChange={(event) => setEditTask(event.target.value)}/>
          {draft.error && <p className="muted">A previous request may already have started work. Changing this specification creates a new request; it does not cancel earlier work.</p>}
          <button type="submit">Save changes</button><button type="button" className="secondary" onClick={() => setEditing(null)}>Cancel edit</button>
        </form> : <p className="draft-task">{draft.request.task}</p>}
        <span className="ticket-meta">Project: {repositoryLabel(draft.request.repository, folders)}</span>
        {draft.request.agent && <span className="ticket-meta">Agent: {agents?.find((agent) => agent.name === draft.request.agent)?.label ?? draft.request.agent}</span>}
        {draft.error && <p className="draft-error" role="alert">{draft.error} You can retry with Send.</p>}
        {editing !== draft.key && <div className="ticket-actions">
          <button type="button" className="secondary" ref={(button) => { if (button) editButtons.current.set(draft.key, button); else editButtons.current.delete(draft.key); }} disabled={pending !== null} onClick={() => { editReturn.current = draft.key; setEditing(draft.key); setEditTask(draft.request.task); setEditRepository(draft.request.repository); setEditAgent(draft.request.agent ?? ''); }}>Edit</button>
          <button type="button" aria-disabled={pending !== null} disabled={queueBlocked} aria-describedby={queueBlocked ? `queue-blocked-${draft.key}` : undefined} onClick={() => void queue(draft.key)}>{pending === draft.key ? 'Sending…' : 'Send'}</button>
          {queueBlocked && <p className="muted disabled-reason" id={`queue-blocked-${draft.key}`}>{setupBlockedReason}</p>}
          <button type="button" className="secondary" disabled={pending === draft.key} onClick={() => setDrafts((rows) => rows.filter((row) => row.key !== draft.key))}>Discard</button>
        </div>}
      </article>)}
    </div>
  </section>;
  const statusLanes = (narrow ? phoneLanes : submittedLanes).map(({ id, title, status, description }) => {
    // A question for the owner sorts first in the attention lane, where it shares the lane with other requests that need the owner. The chosen sort orders the rest, and ties keep the server's order.
    const rows = threads.filter((thread) => matchesThreadQuery(thread, query) && matchesOwnerFilter(thread, ownerFilter) && matchesDueFilter(thread.due_date, thread.status === 'done', dueFilter) && (status === null ? !submittedLanes.some((lane) => laneHolds(lane.status, thread.status)) : laneHolds(status, thread.status))).sort((a, b) => Number(answerPending(b)) - Number(answerPending(a)) || (sortOrder === 'due' ? compareDue(a.due_date, b.due_date) : 0));
    if (status === null && !rows.length) return null;
    return <section className="ticket-lane" data-lane={id} key={id} aria-labelledby={`lane-${id}`}>
      <div className="lane-heading">
        {id === 'attention' && <span className="attention-mark" aria-hidden="true">!</span>}
        <h3 id={`lane-${id}`}>{title}</h3><span className="lane-count">{rows.length}</span>
      </div>
      <p className="lane-caption">{description}</p>
      {id === 'work' && <div role="region" aria-label="Work drop zone" className={`work-drop${dragging ? ' is-ready' : ''}${overWork ? ' is-over' : ''}`}
        onDragOver={(event) => {
          if (!draggedKey.current || inFlight.current) return;
          event.preventDefault();
          event.dataTransfer.dropEffect = 'move';
          setOverWork(true);
        }} onDragLeave={() => setOverWork(false)} onDrop={(event) => {
          if (!draggedKey.current || inFlight.current || event.dataTransfer.getData('application/x-factory-draft') !== draggedKey.current) return;
          event.preventDefault();
          void queue(draggedKey.current);
        }}>
        <span aria-hidden="true">+</span> Drag a draft here, or press Send on its card, to send it
      </div>}
      <div className="ticket-stack">
        {rows.length ? rows.map((thread) => <article className={`ticket${selectedID === thread.id ? ' is-selected' : ''}${thread.mine === false ? ' is-teammate' : ''}`} key={thread.id}>
          <div className="ticket-label"><span>Request</span>{thread.mine === false && <span className="teammate-pill">Teammate</span>}<span className={`ticket-state${thread.stopping ? ' is-stopping' : answerPending(thread) ? ' ticket-badge-answer' : checkWarned(thread) ? ' ticket-badge-check' : checkPassed(thread) ? ' ticket-badge-passed' : ''}`}>{threadWords(thread)}</span></div>
          <button type="button" className="ticket-open thread-select" data-thread-id={thread.id} aria-pressed={selectedID === thread.id} title={thread.id} ref={registerTicket} onClick={() => onSelect(thread.id)}>{threadLabel(thread)}</button>
          {thread.status === 'done' && <CardDelivery thread={thread}/>}
          {thread.mine === false && <span className="ticket-meta teammate-by"><span>Requested by a teammate</span>{thread.project && <span>Project: {repositoryLabel(thread.project, folders)}</span>}</span>}
          {ownerWords(thread) && <span className="ticket-meta ticket-owner">Owner: {ownerWords(thread)}</span>}
          <DueLine due={thread.due_date} done={thread.status === 'done'} />
          <time className="ticket-meta" dateTime={thread.updated_at}>Updated <span className="ticket-when">{new Date(thread.updated_at).toLocaleString()}</span></time>
          {onAskCheck && canAskCheck(thread) && <div className="ticket-actions ticket-check">
            <button type="button" className="secondary" aria-disabled={asking !== null} onClick={() => void askCheck(thread.id)}>{asking === thread.id ? 'Asking…' : 'Ask Factory to check this'}</button>
            {askErrors[thread.id] && <p className="draft-error" role="alert">{askErrors[thread.id]}</p>}
          </div>}
        </article>) : <p className="lane-empty">No requests here.</p>}
      </div>
    </section>;
  });
  // On a phone, Needs attention leads the request lanes (see phoneLanes), and with requests on the board the Drafts lane
  // and its form follow them; New draft in the toolbar jumps to the form. The lanes are one keyed list in the order shown,
  // so keyboard order matches what is seen, and moving the Drafts lane keeps what was typed.
  const draftsLast = narrow && threads.length > 0;
  const orderedLanes = draftsLast ? [...statusLanes, draftsLane] : [draftsLane, ...statusLanes];
  const newDraftJump = draftsLast && scope !== 'project';
  // activeFilters counts the filter and sort choices that differ from their defaults, for the folded summary on a phone.
  const activeFilters = [ownerFilter !== 'any', dueFilter !== 'any', sortOrder !== 'newest', query.trim() !== ''].filter(Boolean).length;

  return <><div className="board-toolbar"><div><strong>Board</strong><span className="board-total">{threads.length} {threads.length === 1 ? 'request' : 'requests'}</span></div>{onScope && <div className="board-scope" role="group" aria-label="Which requests to show"><button type="button" aria-pressed={scope === 'mine'} onClick={() => onScope('mine')}>Mine</button><button type="button" aria-pressed={scope === 'project'} onClick={() => onScope('project')}>Everyone on this project</button></div>}{newDraftJump && <button type="button" className="secondary board-new-draft" onClick={() => { composeField.current?.scrollIntoView({ block: 'center' }); composeField.current?.focus({ preventScroll: true }); }}>New draft</button>}<PhoneFold className="board-filters" summary={<>Filter and sort{activeFilters > 0 && <span className="board-filters-count"> ({activeFilters} active)</span>}</>}><div className="board-filter-fields"><span className="board-owner"><label htmlFor="board-owner-filter">Owner</label><select id="board-owner-filter" value={ownerFilter} onChange={(event) => setOwnerFilter(event.currentTarget.value)}><option value="any">Anyone</option><option value="me">Me</option><option value="none">No owner</option>{people.map((person) => <option key={person.id} value={`id:${person.id}`}>{person.name || person.id}</option>)}</select></span><span className="board-owner"><label htmlFor="board-due-filter">Due</label><select id="board-due-filter" value={dueFilter} onChange={(event) => setDueFilter(event.currentTarget.value as DueFilter)}><option value="any">Any due date</option><option value="overdue">Overdue</option><option value="week">Due in the next 7 days</option><option value="none">No due date</option></select></span><span className="board-owner"><label htmlFor="board-sort">Sort</label><select id="board-sort" value={sortOrder} onChange={(event) => setSortOrder(event.currentTarget.value as 'newest' | 'due')}><option value="newest">Newest first</option><option value="due">Due date, soonest first</option></select></span><label className="board-search">Search requests<input type="search" value={query} onChange={(event) => setQuery(event.target.value)} placeholder="Search by title"/></label></div></PhoneFold></div>
      {(ownerFilter !== 'any' || dueFilter !== 'any') && morePages && <span className="muted board-owner-note">Filters only the requests loaded so far.</span>}{awaitingAnswer.length > 0 && <button type="button" className="answer-jump" onClick={() => onSelect(awaitingAnswer[0].id)}>{awaitingAnswer.length} {awaitingAnswer.length === 1 ? 'request needs' : 'requests need'} your answer<span className="answer-jump-mark" aria-hidden="true">›</span></button>}{noMatches &&<p role="status">No matching requests in the loaded history. <button type="button" className="secondary" onClick={() => setQuery('')}>Clear search</button></p>}{scope !== 'project' && queueBlocked && drafts.length > 0 && queueSetup}<div className="ticket-board">
    {orderedLanes}
  </div></>;
}

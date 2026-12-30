import { Comma, Details } from './details';
import { Select } from './select';
import { Hint } from './hint';
import { hueStyle } from './project-look';
import { useChangeRequest } from './change-request';
import { Updated } from './everything';
import { Icon, IconButton, IconLink } from './icons';
import { ListError, LoadingRows, Page } from './page';
import { useContext, useEffect, useEffectEvent, useLayoutEffect, useRef, useState } from 'react';
import { confirmLayer, MenuButton, useLayer } from './layer';
import { useNarrowScreen } from './phone-fold';
import { phoneLayout } from './layout';
import type { FormEvent, ReactNode } from 'react';
import { FolderName, FolderNames } from './folder-names';
import { RepositoryField } from './repository-field';
import { requestStatus, statuses, StatusChip, type RequestFields, type StatusKey } from './status';
import { announce, useAnnounce } from './announcer';
import { AssigneePicker, assigneeOptions, parseAssignee, personValue } from './assignee-picker';
import { localDay } from './calendar-days';
import { useClockWords } from './card-clock';
import { compareDue, dueWords } from './due-dates';
import { DueDateInput, DueLine } from './thread-due-date';
import { Face } from './face';
import { GoalPlan, nextStep, PlannerField, type Plan, type Proposal } from './goal-plan';
import type { AgentChoice } from './agent-field';
import type { Thread } from './thread-card';
import type { Person } from './thread-owner';
import { unknownPerson } from './version-makers';

type GoalPeople = { people: Person[]; creator?: string };

// GoalRef is the Goal a request belongs to, as a request detail shows it.
export type GoalRef = { id: string; name: string };
// todo counts the tickets no one has started; they are not in progress. An older server leaves it out.
type Progress = { total: number; backlog?: number; todo?: number; review?: number; stopped?: number; done: number; in_progress: number; needs_attention: number };
export type Goal = { id: string; project: string; name: string; description: string; closed: boolean; can_edit: boolean; can_delete: boolean; owner: string; owner_name: string; due_date: string | null; created_by?: string; created_at: string; updated_at: string };
// An older server sends neither plan_state nor proposals. proposals counts those the reader may see.
export type GoalListItem = Goal & { progress: Progress; open_due_dates?: string[]; plan_state?: 'none' | 'assigned' | StatusKey; proposals?: number };
type GoalRequest = RequestFields & { due_date?: string; owner_name?: string; id: string; title: string; mine: boolean; can_open?: boolean; created_at: string; updated_at: string };
type GoalPullRequest = { thread_id: string; title: string; url: string; number: number };
type GoalDetail = { goal: Goal; progress: Progress; requests: GoalRequest[]; pull_requests: GoalPullRequest[];
  // An older server leaves these out, and then the page offers no planning.
  plan?: Plan | null; proposals?: Proposal[]; can_plan_with_agents?: boolean };

const base = '/ui/api/v1';
const loadFailure = 'Factory could not load your goals.';

async function goalCall<T>(path: string, method = 'GET', csrf = '', body?: unknown): Promise<T> {
  const headers: Record<string, string> = {};
  if (body !== undefined) headers['Content-Type'] = 'application/json';
  if (method !== 'GET') headers['X-CSRF-Token'] = csrf;
  const response = await fetch(`${base}${path}`, { method, headers, credentials: 'same-origin', cache: 'no-store', body: body === undefined ? undefined : JSON.stringify(body) });
  if (method === 'DELETE' && response.ok) return undefined as T;
  if (!response.ok) {
    const value = await response.json().catch(() => ({}));
    throw new Error(value.error?.message || 'Factory could not save this change. Try again.');
  }
  return response.json();
}

// goalIDFromHash reads the Goal ID from a #goal/<id> link.
export function goalIDFromHash(hash: string): string {
  return decodeURIComponent(hash.replace(/^#goal\//, ''));
}

// requestRank puts the work that needs the reader first. A failed run needs attention, and queued work is under way.
const requestRank: Record<StatusKey, number> = { needs_you: 0, failed: 0, review: 1, working: 2, queued: 2, todo: 3, stopped: 4, done: 5 };

function GoalProgress({ progress }: { progress: Progress }) {
  const summary = `${progress.done} of ${progress.total} done`;
  const counts = [
    { n: progress.backlog, status: statuses.todo, word: 'in Backlog' },
    { n: progress.todo, status: statuses.todo, word: 'to do' },
    { n: progress.in_progress, status: statuses.working, word: 'in progress' },
    { n: progress.needs_attention, status: statuses.needs_you, word: progress.needs_attention === 1 ? 'needs attention' : 'need attention' },
    { n: progress.review, status: statuses.review, word: statuses.review.word.toLowerCase() },
    { n: progress.stopped, status: statuses.stopped, word: statuses.stopped.word.toLowerCase() },
  ].filter(({ n }) => n);
  return (
    <div className="goal-progress">
      <span className="goal-total">{summary}</span>
      <progress value={progress.done} max={progress.total} aria-label={summary}/>
      {counts.length > 0 && <div className="goal-counts">{counts.map(({ n, status, word }) => {
        const label = `${n} ${word}`;
        return <span key={word} role="img" title={label} aria-label={label} data-tone={status.tone}>
          <Icon name={status === statuses.needs_you ? 'warning' : status.icon}/>{n}
        </span>;
      })}</div>}
    </div>
  );
}

function ownerName(id: string, name: string) {
  return name && name !== id ? name : unknownPerson;
}

function GoalFacts({ goal }: { goal: Goal }) {
  if (!goal.owner && !goal.due_date) return null;
  return <div className="goal-facts muted">
    {goal.owner && <Face name={ownerName(goal.owner, goal.owner_name)}/>}
    {goal.due_date && <DueLine due={goal.due_date} done={goal.closed} showYear={!goal.due_date.startsWith(`${new Date().getFullYear()}-`)}/>}
  </div>;
}

function GoalFields({ people, owner, name, day, pending, setOwner, setDay, action }: {
  people: Person[]; owner: string; name: string; day: string; pending: boolean;
  setOwner: (id: string) => void; setDay: (day: string) => void; action?: ReactNode;
}) {
  const value = owner ? personValue(owner) : '';
  const options = assigneeOptions(people.map(({ id, name }) => ({ id, name: ownerName(id, name) })), undefined, {
    withAgents: false, keep: [{ value, name: ownerName(owner, name), agent: false, disabled: true }],
  });
  return <>
    <div><label htmlFor="goal-owner">Owner</label>
      <AssigneePicker id="goal-owner" label="Owner" value={value} options={options} disabled={pending} onPick={(next) => {
        const choice = parseAssignee(next);
        setOwner(choice.kind === 'person' ? choice.id : '');
      }}/>
    </div>
    <div className="goal-due-field"><label htmlFor="goal-date">Due date</label><DueDateInput id="goal-date" value={day} disabled={pending} changed={setDay}/>{action}</div>
  </>;
}

function GoalFolder({ alias }: { alias: string }) {
  const label = useContext(FolderNames)(alias);
  return label.project ? <FolderName label={label}/> : <span className="two-lines" title={label.text}>{label.text}</span>;
}

const goalsPath = (project: string) => `/goals${project ? `?project=${encodeURIComponent(project)}` : ''}`;

function goalRank(goal: GoalListItem, late: number, today: string) {
  if (goal.closed) return 4;
  if (goal.progress.needs_attention || goal.plan_state === 'failed' || goal.plan_state === 'needs_you') return 0;
  if (late || (goal.due_date && goal.due_date < today)) return 1;
  if (goal.progress.review || goal.proposals || goal.plan_state === 'review') return 2;
  return 3;
}

function LateTickets({ count }: { count: number }) {
  return count ? <span className="goal-late">{count} {count === 1 ? 'ticket' : 'tickets'} late</span> : null;
}

function ticketState(thread: Thread) {
  return `${thread.id} ${requestStatus(thread).key} ${thread.due_date ?? ''} ${thread.updated_at}`;
}

// Board rows don't carry goal membership. Check even a quiet Board every 15 seconds,
// and group bursts of ticket changes into at most one background read per second.
function useGoalRefresh(loaded: boolean, threads: Thread[], refresh: () => Promise<void>) {
  const states = threads.map(ticketState).join('\n');
  const previous = useRef(states);
  const check = useEffectEvent(async (due: boolean) => {
    if (document.hidden || (!due && previous.current === states)) return false;
    previous.current = states;
    await refresh();
    return true;
  });
  useEffect(() => {
    if (!loaded) return;
    let reading = false;
    let next = Date.now() + 15000;
    const timer = window.setInterval(async () => {
      if (reading) return;
      reading = true;
      if (await check(Date.now() >= next)) next = Date.now() + 15000;
      reading = false;
    }, 1000);
    return () => window.clearInterval(timer);
  }, [loaded]);
}

// GoalsPage lists the Goals the person can read, optionally for one project.
export function GoalsPage({ csrf, repositories, people, creator, threads }: GoalPeople & { csrf: string; repositories?: string[]; threads: Thread[] }) {
  const folderName = useContext(FolderNames);
  const [project, setProject] = useState('');
  const [goals, setGoals] = useState<GoalListItem[]>();
  const [failed, setFailed] = useState(false);
  const [creating, setCreating] = useState(false);
  const [showClosed, setShowClosed] = useState(false);
  const [attempt, setAttempt] = useState(0);
  const [pending, setPending] = useState(false);
  useEffect(() => {
    let active = true;
    setGoals(undefined);
    setPending(true);
    goalCall<{ goals: GoalListItem[] }>(goalsPath(project))
      .then((value) => { if (active) { setGoals(value.goals); setFailed(false); } })
      .catch(() => { if (active) setFailed(true); })
      .finally(() => { if (active) setPending(false); });
    return () => { active = false; };
  }, [project, attempt]);
  const reading = useRef(0);
  async function refresh() {
    const read = ++reading.current;
    try {
      const value = await goalCall<{ goals: GoalListItem[] }>(goalsPath(project));
      if (read === reading.current) setGoals(value.goals);
    } catch { /* Keep the last list until the next check. */ }
  }
  useEffect(() => { reading.current++; }, [project]);
  useGoalRefresh(!!goals, threads, refresh);
  const today = useClockWords(() => localDay(new Date()));
  const shown = goals?.filter((goal) => showClosed || !goal.closed).map((goal) => {
    const late = goal.open_due_dates?.filter(day => day < today).length ?? 0;
    return { goal, late, rank: goalRank(goal, late, today) };
  }).sort((a, b) => a.rank - b.rank || compareDue(a.goal.due_date ?? undefined, b.goal.due_date ?? undefined));
  // The filter popover is a non-modal layer, so Escape and focus return follow the shared rules.
  const filters = useRef<HTMLDivElement>(null);
  const [filtersOpen, setFiltersOpen] = useState(false);
  useLayer(filters, filtersOpen, { close: () => filters.current?.hidePopover(), initialFocus: 'none' });
  useAnnounce(failed && loadFailure, 'assertive');
  useAnnounce(!failed && !goals && 'Loading goals', 'polite', 1000);
  return (
    <Page id="goals" className="goals-page" title={creating ? 'New goal' : 'Goals'}
      count={!creating && <Hint id="goal-definition" label="About goals">A goal groups related tickets in one project so you can follow their progress together.</Hint>}
      tools={!creating && <>
        <IconButton icon="filter" label="Filter goals" title="Filter goals" popoverTarget="goal-filters" className={project || showClosed ? 'filtered' : ''} aria-describedby={project || showClosed ? 'goal-filters-on' : undefined}/>
        {(project || showClosed) && <span id="goal-filters-on" className="visually-hidden">Filters on</span>}
        <div id="goal-filters" className="goal-filters" popover="auto" ref={filters} onToggle={(event) => setFiltersOpen(event.newState === 'open')}>
          <label htmlFor="goal-filter">Project</label>
          <Select projects listboxLabel="Project" id="goal-filter" value={project} onChange={(event) => setProject(event.target.value)}>
            <option value="">All projects</option>
            {repositories?.map((name) => <option key={name} value={name}>{folderName(name).text}</option>)}
          </Select>
          <label className="goal-toggle"><input type="checkbox" checked={showClosed} onChange={(event) => setShowClosed(event.target.checked)}/> Show closed goals</label>
        </div>
        <button type="button" className="page-create" onClick={() => setCreating(true)}>New goal</button>
      </>}
      messages={!creating && failed && <ListError message={loadFailure} pending={pending} retry={() => setAttempt((value) => value + 1)}/>}>
      {creating && <GoalForm people={people} creator={creator} csrf={csrf} repositories={repositories} cancel={() => setCreating(false)}/>}
      {!creating && <>
        {!failed && !goals && <LoadingRows/>}
        {goals && goals.length === 0 && <div className="empty">
          <p>{project ? 'No goals in this project.' : 'No goals yet.'}</p>
        </div>}
        {goals && goals.length > 0 && shown?.length === 0 && <p className="muted">No open goals.</p>}
        {shown && shown.length > 0 && (
          <ul className="goal-list">
            {shown.map(({ goal, late }) => {
              const next = nextStep(goal);
              return <li key={goal.id} className="goal-card" style={hueStyle(folderName(goal.project).project?.id ?? goal.project)}>
                <div className="goal-identity">
                  <a className="goal-link" href={`#goal/${encodeURIComponent(goal.id)}`} title={goal.name}><span className="two-lines">{goal.name}</span></a>
                  <Details className="muted" items={[<GoalFolder alias={goal.project}/>, goal.closed && 'Closed', late > 0 && <LateTickets count={late}/>]}/>
                </div>
                {next && <span className="goal-next" data-tone={next.tone}>{next.text}</span>}
                <GoalFacts goal={goal}/>
              </li>;
            })}
          </ul>
        )}
      </>}
    </Page>
  );
}

// GoalForm creates a Goal in one project and opens it.
export function GoalForm({ csrf, repositories, cancel, people, creator }: GoalPeople & { csrf: string; repositories?: string[]; cancel?: () => void }) {
  const [project, setProject] = useState(repositories?.length === 1 ? repositories[0] : '');
  const [owner, setOwner] = useState(creator ?? '');
  const [day, setDay] = useState('');
  const [name, setName] = useState('');
  const [description, setDescription] = useState('');
  const [pending, setPending] = useState(false);
  const [error, setError] = useState('');
  async function create(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (pending) return;
    setPending(true);
    setError('');
    try {
      const value = await goalCall<{ goal: Goal }>('/goals', 'POST', csrf, { project, name, description, owner, due_date: day || null });
      window.location.hash = `#goal/${encodeURIComponent(value.goal.id)}`;
    } catch (failure) {
      setError((failure as Error).message);
    } finally {
      setPending(false);
    }
  }
  useAnnounce(error, 'assertive');
  return (
    <form className="goal-form" onSubmit={create} aria-label="New goal">
      <RepositoryField id="goal-project" label="Project" repositories={repositories} onChange={setProject}/>
      <div className="label-hint"><label htmlFor="goal-name">Goal name</label><Hint id="goal-example" label="Goal example">Name the outcome, like “Launch the spring menu”. Everyone on this project can see this.</Hint></div>
      <input id="goal-name" autoFocus={!!project} name="name" maxLength={80} required autoComplete="off" aria-describedby="goal-example" value={name} onChange={(event) => setName(event.target.value)}/>
      <label htmlFor="goal-description">What does done look like? (optional)</label>
      <textarea id="goal-description" name="description" rows={3} maxLength={1000} value={description} onChange={(event) => setDescription(event.target.value)}/>
      <div className="goal-assignment">
        <GoalFields people={people} owner={owner} name={owner === creator ? 'You' : ''} day={day} pending={pending} setOwner={setOwner} setDay={setDay}/>
      </div>
      {error && <p className="notice error" data-message="error">{error}</p>}
      <div className="goal-actions">
        <button type="submit" aria-busy={pending || undefined} disabled={pending || !project} aria-describedby={!pending && !project ? 'goal-create-reason' : undefined}>{pending ? 'Creating…' : 'Create goal'}</button>
        {!pending && !project && <p className="muted disabled-reason" id="goal-create-reason">Choose a project to create a goal.</p>}
        {cancel && <button type="button" className="secondary" onClick={cancel}>Cancel</button>}
      </div>
    </form>
  );
}

function GoalAssignment({ goal, people, pending, update, children }: {
  goal: Goal; people: Person[]; pending: boolean; update: (fields: { owner: string } | { due_date: string | null }) => void; children?: ReactNode;
}) {
  const saved = goal.due_date ?? '';
  const [draft, setDraft] = useState<string>();
  const day = draft ?? saved;
  if (draft === saved) setDraft(undefined);
  return <div className="goal-assignment">
    <GoalFields people={people} owner={goal.owner} name={goal.owner_name} day={day} pending={pending} setOwner={(owner) => update({ owner })} setDay={setDraft}
      action={day !== saved ? <IconButton icon="save" label="Save due date" disabled={pending} onClick={() => update({ due_date: day || null })}/>
        : goal.due_date && <IconButton icon="close" label="Clear due date" disabled={pending} onClick={() => update({ due_date: null })}/>}/>
    {children}
  </div>;
}

// GoalPage shows one Goal with its plan, progress, requests and pull requests.
export function GoalPage({ csrf, id, people, agents, threads, agentOf, onNewTicket }: {
  people: Person[]; agents?: AgentChoice[]; csrf: string; id: string; threads: Thread[]; agentOf: (id: string) => string | undefined; onNewTicket: (goal: Goal) => void;
}) {
  const cr = useChangeRequest();
  const folderName = useContext(FolderNames);
  const [detail, setDetail] = useState<GoalDetail>();
  const [failed, setFailed] = useState(false);
  const [pending, setPending] = useState(false);
  const editButton = useRef<HTMLButtonElement>(null);
  const [editing, setEditing] = useState(false);
  const [confirmDelete, setConfirmDelete] = useState(false);
  const [notice, setNotice] = useState('');
  const phone = useNarrowScreen(phoneLayout);
  // The error stays until a load succeeds, so a retry never takes the focused button away.
  const load = () => {
    setPending(true);
    return goalCall<GoalDetail>(`/goals/${encodeURIComponent(id)}`)
      .then((value) => { setDetail(value); setFailed(false); })
      .catch(() => setFailed(true))
      .finally(() => setPending(false));
  };
  useEffect(() => {
    setDetail(undefined);
    setFailed(false);
    setEditing(false);
    setConfirmDelete(false);
    setNotice('');
    void load();
    // load is a new function each render; the Goal is read again only when its id changes.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [id]);
  // refresh reads the goal again behind what is shown, after a planning decision or ticket change.
  const reading = useRef(0);
  const focusPlan = useRef(false);
  useLayoutEffect(() => {
    if (focusPlan.current) document.getElementById('goal-plan-title')?.focus();
    focusPlan.current = false;
  }, [detail]);
  async function refresh() {
    const read = ++reading.current;
    try {
      const value = await goalCall<GoalDetail>(`/goals/${encodeURIComponent(id)}`);
      if (read !== reading.current) return;
      focusPlan.current = !!value.plan && document.activeElement?.id === 'goal-planner';
      setDetail(value);
      const count = value.proposals?.length ?? 0;
      if (count > (detail?.proposals?.length ?? 0)) announce(count === 1 ? '1 proposed ticket' : `${count} proposed tickets`);
    } catch { /* Keep the last goal until the next check. */ }
  }
  useEffect(() => { reading.current++; }, [id]);
  useGoalRefresh(!!detail, threads, refresh);
  async function remove() {
    try {
      await goalCall<void>(`/goals/${encodeURIComponent(id)}`, 'DELETE', csrf);
      window.location.hash = '#goals';
    } catch (failure) {
      setNotice((failure as Error).message);
    }
  }
  function applyGoal(goal: Goal) {
    reading.current++;
    setDetail((current) => current && { ...current, goal });
  }
  async function update(fields: Partial<Pick<Goal, 'closed' | 'owner' | 'due_date'>>) {
    if (!detail) return;
    setNotice('');
    setPending(true);
    try {
      const { goal } = await goalCall<{ goal: Goal }>(`/goals/${encodeURIComponent(id)}`, 'PUT', csrf, fields);
      applyGoal(goal);
      announce('Goal updated.');
    } catch (failure) {
      setNotice((failure as Error).message);
    } finally {
      setPending(false);
    }
  }
  const today = useClockWords(() => localDay(new Date()));
  const tickets = detail?.requests.map(request => {
    const status = requestStatus(request);
    const late = status.key !== 'done' && !!request.due_date && request.due_date < today;
    const rank = requestRank[status.key];
    return { request, status, late, rank: rank === 0 ? 0 : late ? 1 : rank + 1 };
  }).sort((a, b) => a.rank - b.rank || compareDue(a.request.due_date, b.request.due_date)) ?? [];
  const overdue = dueWords(detail?.goal.due_date ?? undefined, !!detail?.goal.closed)?.overdue;
  const state = detail?.goal.closed ? 'Closed' : overdue ? 'Overdue' : 'Open';
  // The message is empty while a retry runs, so a second failure is read again.
  useAnnounce(failed && !pending && 'Factory could not open this goal.', 'assertive');
  useAnnounce(!failed && !detail && 'Loading goal', 'polite', 1000);
  useAnnounce(notice, 'assertive');
  return (
    <Page id="goal" className="goal-page" title={detail ? <span title={detail.goal.name}>{detail.goal.name}</span> : 'Goal'}
      back={<IconLink className="goal-back" icon="back" label="All goals" href="#goals" />}
      subtitle={detail && <span className="goal-meta"><span className="muted"><FolderName label={folderName(detail.goal.project)}/></span> <span className={`goal-state ${state.toLowerCase()}`}>{state}</span></span>}
      tools={detail?.goal.can_edit && <>
        <IconButton ref={editButton} icon={editing ? 'close' : 'edit'} label={editing ? 'Close editor' : 'Edit goal'} aria-expanded={editing} onClick={() => setEditing((value) => !value)} />
        {/* On a phone the title row keeps room for the goal's name: closing and deleting fold behind one menu. */}
        {phone ? <MenuButton label="More goal actions" className="page-more" menuClassName="page-more-menu">
          <button type="button" className="secondary" disabled={pending} onClick={() => void update({ closed: !detail.goal.closed })}>{detail.goal.closed ? 'Reopen goal' : 'Close goal'}</button>
          {detail.goal.can_delete && <button type="button" className="secondary danger-text" onClick={() => {
            void confirmLayer({ title: 'Delete this goal?', body: 'Its tickets stay.', action: 'Delete goal', danger: true })
              .then((ok) => { if (ok) void remove(); });
          }}>Delete goal</button>}
        </MenuButton> : <>
        <button type="button" className="secondary" disabled={pending} onClick={() => void update({ closed: !detail.goal.closed })}>{detail.goal.closed ? 'Reopen goal' : 'Close goal'}</button>
        {detail.goal.can_delete && !confirmDelete && <IconButton icon="trash" className="danger-icon" label="Delete goal" onClick={() => setConfirmDelete(true)} />}
        {detail.goal.can_delete && confirmDelete && <>
          <span className="muted">Delete this goal? Its tickets stay.</span>
          <button type="button" className="danger" onClick={() => void remove()}>Yes, delete goal</button>
          <button type="button" className="secondary" onClick={() => setConfirmDelete(false)}>Keep goal</button>
        </>}
        </>}
      </>}
      messages={<>
        {failed && <ListError message="Factory could not open this goal. It may not exist, or you may not be able to see it." pending={pending} retry={() => void load()}/>}
        {notice && <p className="notice error" data-message="error">{notice}</p>}
      </>}>
      {!failed && !detail && <LoadingRows/>}
      {detail && (
        <>
          {!editing && (detail.goal.can_edit ? <GoalAssignment key={detail.goal.id} goal={detail.goal} people={people} pending={pending} update={update}>
            {detail.plan === null && !detail.goal.closed && <PlannerField goal={detail.goal} people={people} agents={agents} withAgents={!!detail.can_plan_with_agents} csrf={csrf} changed={refresh}/>}
          </GoalAssignment> : <GoalFacts goal={detail.goal}/>)}
          {!editing && detail.goal.description && <p className="goal-description">{detail.goal.description}</p>}
          {editing && detail.goal.can_edit && <section className="goal-owner" aria-label="Edit goal">
            <GoalEditor csrf={csrf} goal={detail.goal} saved={(goal) => { applyGoal(goal); setEditing(false); editButton.current?.focus(); }} fail={setNotice}/>
          </section>}
          <GoalPlan goal={detail.goal} plan={detail.plan ?? null} proposals={detail.proposals ?? []} agents={agents} csrf={csrf} changed={refresh}/>
          <section aria-labelledby="goal-requests-title">
            <div className="goal-section-head">
              <h2 id="goal-requests-title">Tickets</h2>
              <LateTickets count={tickets.filter(ticket => ticket.late).length}/>
              {!detail.goal.closed && <IconButton icon="plus" label="New ticket for this goal" title="New ticket" onClick={() => onNewTicket(detail.goal)}/>}
            </div>
            {detail.progress.total > 0 && <div className="goal-recap" style={hueStyle(folderName(detail.goal.project).project?.id ?? detail.goal.project)}><GoalProgress progress={detail.progress}/></div>}
            {detail.requests.length === 0 ? <div className="empty"><p>No tickets yet.</p></div> : <ul className="goal-requests">
              {tickets.map(({ request, status }) => {
                const title = request.title || (request.mine ? 'Untitled ticket' : "Someone else's ticket");
                const name = <span className="two-lines" title={title}>{title}</span>;
                // An older server does not say which requests open, so only the reader's own are links there.
                const thread = (request.can_open ?? request.mine) && threads.find(item => item.id === request.id);
                const agent = thread && agentOf(request.id);
                const owner = request.owner_name ?? (thread && thread.owner && ownerName(thread.owner, thread.owner_name ?? ''));
                return <li key={request.id}>
                  <span>{request.can_open ?? request.mine ? <a href={'#request/' + encodeURIComponent(request.id)}>{name}</a> : name}<Comma/></span>
                  <span className="goal-request-state">
                    {(owner || agent) && <span className="goal-team">
                      {agent && <Face name={agent} agent/>}
                      {owner && <Face name={owner}/>}
                    </span>}
                    <span className="goal-when">{request.due_date ? <DueLine due={request.due_date} done={status.key === 'done'}/> : <Updated time={request.updated_at}/>}<Comma/></span>
                    <StatusChip status={status} className="status"/>
                  </span>
                </li>;
              })}
            </ul>}
          </section>
          {detail.pull_requests.length > 0 && <section aria-labelledby="goal-pr-title">
            <h2 id="goal-pr-title">{cr.title}s</h2>
            <ul className="goal-pulls">
              {detail.pull_requests.map((pull) => (
                <li key={pull.thread_id + pull.url}>
                  <a className="goal-link" href={pull.url} target="_blank" rel="noreferrer">{pull.title || cr.label(pull.number)}</a>
                  {pull.title && <span className="muted">{cr.prefix}{pull.number}</span>}
                </li>
              ))}
            </ul>
          </section>}
        </>
      )}
    </Page>
  );
}

function GoalEditor({ csrf, goal, saved, fail }: { csrf: string; goal: Goal; saved: (goal: Goal) => void; fail: (message: string) => void }) {
  const [name, setName] = useState(goal.name);
  const [description, setDescription] = useState(goal.description);
  const [pending, setPending] = useState(false);
  async function save(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (pending) return;
    setPending(true);
    try {
      const value = await goalCall<{ goal: Goal }>(`/goals/${encodeURIComponent(goal.id)}`, 'PUT', csrf, { ...(name !== goal.name && { name }), ...(description !== goal.description && { description }) });
      saved(value.goal);
    } catch (failure) {
      fail((failure as Error).message);
    } finally {
      setPending(false);
    }
  }
  return (
    <form className="goal-form" onSubmit={save} aria-label="Goal details">
      <label htmlFor="edit-goal-name">Goal name</label>
      <input id="edit-goal-name" autoFocus name="name" maxLength={80} required autoComplete="off" value={name} onChange={(event) => setName(event.target.value)}/>
      <label htmlFor="edit-goal-description">What does done look like? (optional)</label>
      <textarea id="edit-goal-description" name="description" rows={3} maxLength={1000} value={description} onChange={(event) => setDescription(event.target.value)}/>
      <button type="submit" aria-busy={pending || undefined} disabled={pending}>{pending ? 'Saving…' : 'Save goal'}</button>
    </form>
  );
}

// GoalSelect picks an open Goal in one project. The current Goal stays listed even when closed.
// Goals from another project are never shown: the list is kept with the project it was loaded for.
export function GoalSelect({ id, label = 'Goal', csrf, repository, value, current, onChange, disabled, hideWhenEmpty, hideLabel }: {
  id: string;
  label?: string;
  csrf?: string;
  repository: string;
  value: string;
  current?: GoalRef | null;
  onChange: (goalID: string) => void;
  disabled?: boolean;
  // hideWhenEmpty omits the picker when the project has no open goals, or when the goals did not load.
  // The request composer uses it: a failed fetch there means "no goal", so the composer keeps its height
  // and shows no note. Pages that have a goal to show keep the note and its Try again button.
  hideWhenEmpty?: boolean;
  // hideLabel keeps the label for screen readers only, where the picked value says what the control is.
  hideLabel?: boolean;
}) {
  const [loaded, setLoaded] = useState<{ repository: string; goals: Goal[]; failed: boolean }>();
  const [attempt, setAttempt] = useState(0);
  const [pending, setPending] = useState(false);
  useEffect(() => {
    let active = true;
    if (!repository) return () => { active = false; };
    setPending(true);
    goalCall<{ goals: GoalListItem[] }>(`/goals?project=${encodeURIComponent(repository)}`, 'GET', csrf)
      .then((result) => { if (active) setLoaded({ repository, goals: result.goals.filter((goal) => !goal.closed), failed: false }); })
      .catch(() => { if (active) setLoaded({ repository, goals: [], failed: true }); })
      .finally(() => { if (active) setPending(false); });
    return () => { active = false; };
  }, [repository, csrf, attempt]);
  const list = loaded?.repository === repository ? loaded : undefined;
  const failed = list?.failed ?? false;
  const options: GoalRef[] = (list?.goals ?? []).map((goal) => ({ id: goal.id, name: goal.name }));
  if (current && value === current.id && !options.some((option) => option.id === current.id)) options.push(current);
  // A background load that fails is news, not an error in the person's own action; a hidden picker says nothing.
  useAnnounce(failed && !(hideWhenEmpty && options.length === 0) && 'Factory could not load the goals for this project.');
  if (hideWhenEmpty && options.length === 0) return null;
  return (
    <>
      <label htmlFor={id} className={hideLabel ? 'sr-only' : undefined}>{label}</label>
      <Select listboxLabel={label} id={id} value={value} disabled={disabled || !repository} onChange={(event) => onChange(event.target.value)}>
        <option value="">No goal</option>
        {options.map((option) => <option key={option.id} value={option.id}>{option.name}</option>)}
      </Select>
      {failed && <p className="muted" data-message="note">Factory could not load the goals for this project. <button type="button" className="secondary" disabled={pending} onClick={() => setAttempt((value) => value + 1)}>Try again</button></p>}
      {!repository && <p className="muted">Choose a project to pick a goal.</p>}
    </>
  );
}

// ThreadGoalControl shows a request's Goal. Its owner, or an operator, may change it.
export function ThreadGoalControl({ threadID, repository, goal, csrf, changed }: {
  threadID: string;
  repository: string;
  goal: GoalRef | null;
  csrf: string;
  changed: (goal: GoalRef | null) => void;
}) {
  const [choice, setChoice] = useState(goal?.id ?? '');
  const [pending, setPending] = useState(false);
  const [notice, setNotice] = useState('');
  useEffect(() => { setChoice(goal?.id ?? ''); setNotice(''); }, [goal?.id, threadID]);
  const unchanged = choice === (goal?.id ?? '');
  async function save(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (pending || unchanged) return;
    setPending(true);
    setNotice('');
    try {
      const value = await goalCall<{ goal: GoalRef | null }>(`/threads/${encodeURIComponent(threadID)}/goal`, 'PUT', csrf, { goal_id: choice || null });
      changed(value.goal);
      setNotice(value.goal ? 'Goal updated.' : 'Ticket removed from its goal.');
      announce(value.goal ? 'Goal updated.' : 'Ticket removed from its goal.');
    } catch (failure) {
      setNotice((failure as Error).message);
      announce((failure as Error).message, 'assertive');
    } finally {
      setPending(false);
    }
  }
  return (
    <form className="thread-goal" onSubmit={save} aria-label="Ticket goal">
      <GoalSelect id="thread-goal-select" label="Change goal" csrf={csrf} repository={repository} value={choice} current={goal} onChange={setChoice} disabled={pending}/>
      <div className="goal-actions">
        <button type="submit" className="secondary" aria-busy={pending || undefined} disabled={pending || unchanged} aria-describedby={unchanged && !pending ? 'thread-goal-save-reason' : undefined}>{pending ? 'Saving…' : 'Save goal'}</button>
        {unchanged && !pending && <span className="muted disabled-reason" id="thread-goal-save-reason">Pick a different goal to turn on Save.</span>}
      </div>
      {notice && <p className="muted" data-message="note">{notice}</p>}
    </form>
  );
}

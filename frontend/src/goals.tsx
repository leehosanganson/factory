import { TicketLinks } from './reply-text';
import { ProjectSourceContext } from './project-source';
import { Markdown } from './markdown';
import { Details } from './details';
import { Select } from './select';
import { Hint } from './hint';
import { hueStyle } from './project-look';
import { useChangeRequest } from './change-request';
import { Updated } from './updated';
import { Icon, IconButton, IconLink } from './icons';
import { ListError, LoadingRows, Page } from './page';
import { useContext, useEffect, useEffectEvent, useLayoutEffect, useRef, useState } from 'react';
import { confirmLayer, MenuButton, useLayer } from './layer';
import type { FormEvent, ReactNode } from 'react';
import { FolderName, FolderNames } from './folder-names';
import { RepositoryField } from './repository-field';
import { requestStatus, StateMark, type RequestFields, type StatusKey } from './status';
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
type GoalChange = Partial<Pick<Goal, 'closed' | 'owner' | 'due_date'>>;
type GoalRequest = RequestFields & { due_date?: string; owner_name?: string; id: string; title: string; mine: boolean; can_open?: boolean; created_at: string; updated_at: string };
type GoalPullRequest = { thread_id: string; title: string; url: string; number: number };
type GoalDetail = { goal: Goal; progress: Progress; requests: GoalRequest[]; pull_requests: GoalPullRequest[];
  // An older server leaves these out, and then the page offers no planning.
  plan?: Plan | null; proposals?: Proposal[]; can_plan_with_agents?: boolean };

const base = '/ui/api/v1';
const loadFailure = 'Factory could not load your goals.';

async function goalCall<T>(path: string, method = 'GET', csrf = '', body?: unknown): Promise<T> {
  if (body && typeof body === 'object' && 'description' in body && typeof body.description === 'string' && [...body.description.trim()].length > 1000) {
    throw new Error('Use at most 1,000 characters for the goal description.');
  }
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

const groups = ['Needs you', 'Late', 'In progress', 'Ready to review', 'Todo', 'Backlog', 'Stopped', 'Done'];

function ticketGroup(request: GoalRequest, today: string) {
  const status = requestStatus(request);
  if (status.key === 'failed' || status.key === 'needs_you') return 'Needs you';
  if (status.key !== 'done' && request.due_date && request.due_date < today) return 'Late';
  if (status.key === 'working' || status.key === 'queued') return 'In progress';
  return status.word;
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

function GoalFields({ people, owner, name, day, pending, setOwner, setDay }: {
  people: Person[]; owner: string; name: string; day: string; pending: boolean;
  setOwner: (id: string) => void; setDay: (day: string) => void;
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
    <div className="goal-due-field"><label htmlFor="goal-date">Due date</label><DueDateInput id="goal-date" value={day} disabled={pending} changed={setDay}/></div>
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
      <textarea id="goal-description" name="description" rows={3} value={description} onChange={(event) => setDescription(event.target.value)}/>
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
  const [day, setDay] = useState<string>();
  const value = goal.owner ? personValue(goal.owner) : '';
  const options = assigneeOptions(people.map(({ id, name }) => ({ id, name: ownerName(id, name) })), undefined, {
    withAgents: false, keep: [{ value, name: ownerName(goal.owner, goal.owner_name), agent: false, disabled: true }],
  });
  const clear = !!goal.due_date && day === goal.due_date;
  const trigger = useRef<HTMLButtonElement>(null);
  const close = () => {
    setDay(undefined);
    requestAnimationFrame(() => trigger.current?.focus());
  };
  return <div className="goal-strip">
    <GoalFolder alias={goal.project}/>
    <AssigneePicker quiet id="goal-owner" label="Owner" value={value} options={options} disabled={pending} onPick={next => {
      const choice = parseAssignee(next);
      update({owner: choice.kind === 'person' ? choice.id : ''});
    }}/>
    {day === undefined ? <button ref={trigger} className="quiet" disabled={pending} onClick={() => setDay(goal.due_date ?? '')}>
      {goal.due_date ? <><DueLine due={goal.due_date} done={goal.closed}/><span className="sr-only">, change due date</span></> : 'Set due date'}<Icon name="chevronDown"/>
    </button> : <span className="goal-date-edit">
      <DueDateInput id="goal-date" typed={{ autoFocus: true, 'aria-label': 'Due date', onKeyDown: event => { if (event.key === 'Escape') close(); } }} value={day} changed={setDay}/>
      <IconButton icon={clear ? "trash" : "save"} label={clear ? "Clear due date" : "Save due date"} disabled={pending} onClick={() => { update({ due_date: clear ? null : day || null }); close(); }}/>
      <IconButton icon="close" label="Cancel" onClick={close}/>
    </span>}
    {children}
  </div>;
}

function GoalStory({ detail }: { detail: GoalDetail }) {
  const { description: text, project } = detail.goal;
  const projects = useContext(ProjectSourceContext);
  const repository = projects?.githubRepositories.get(project);
  const url = repository ? 'https://github.com/' + repository : projects?.linkURLs[project];
  const pull = detail.pull_requests?.find(p => detail.requests.some(row => row.id === p.thread_id && (row.can_open ?? row.mine)));
  const repo = /^https:\/\/github\.com\/[\w.-]+\/[\w.-]+(?=\/pull\/\d+)/.exec(pull?.url ?? '')?.[0]
    ?? /^(https:\/\/github\.com\/[\w.-]+\/[\w.-]+?)(?:\.git)?\/?$/i.exec(url ?? '')?.[1];
  const [open, setOpen] = useState(false);
  const story = useRef<HTMLDivElement>(null);
  const [preview, setPreview] = useState<number>();
  useLayoutEffect(() => {
    const markdown = story.current!.firstElementChild as HTMLElement;
    // Keep the last complete paragraph or list within about five lines, even after rotation.
    const observer = new ResizeObserver(() => {
      const line = parseFloat(getComputedStyle(markdown).lineHeight);
      const top = markdown.getBoundingClientRect().top;
      const ends = Array.from(markdown.children, child => child.getBoundingClientRect().bottom - top);
      setPreview(markdown.offsetHeight > line * 6 ? ends.filter(end => end <= line * 6).pop() ?? line * 5 : undefined);
    });
    observer.observe(markdown);
    return () => observer.disconnect();
  }, [text]);
  const source = text.replaceAll('](#request/', '](' + location.origin + location.pathname + '#request/');
  return <div className="goal-story">
    <div ref={story} style={{ maxHeight: open ? undefined : preview }} onFocus={event => {
      if (event.target.getBoundingClientRect().bottom > event.currentTarget.getBoundingClientRect().bottom) setOpen(true);
    }}>
      <TicketLinks value={{ repo }}><Markdown source={source}/></TicketLinks>
    </div>
    {preview !== undefined && <button className="quiet" aria-expanded={open} onClick={() => setOpen(!open)}>{open ? 'Show less' : 'Show more'}</button>}
  </div>;
}

// GoalPage shows one Goal with its plan, progress, requests and pull requests.
export function GoalPage({ csrf, id, people, agents, threads, agentOf, onNewTicket }: {
  people: Person[]; agents?: AgentChoice[]; csrf: string; id: string; threads: Thread[]; agentOf: (id: string) => string | undefined; onNewTicket: (goal: Goal) => void;
}) {
  const cr = useChangeRequest();
  const [retry, setRetry] = useState<GoalChange>();
  const [folded, setFolded] = useState(['Done']);
  const [detail, setDetail] = useState<GoalDetail>();
  const [failed, setFailed] = useState(false);
  const [pending, setPending] = useState(false);
  const editButton = useRef<HTMLButtonElement>(null);
  const [editing, setEditing] = useState(false);
  const [notice, setNotice] = useState('');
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
    setFolded(['Done']);
    setRetry(undefined);
    setNotice('');
    void load();
    // load is a new function each render; the Goal is read again only when its id changes.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [id]);
  // refresh reads the goal again behind what is shown, after a planning decision or ticket change.
  const reading = useRef(0);
  const focusPlan = useRef(false);
  const focusTicket = useRef<string>('');
  useLayoutEffect(() => {
    if (focusPlan.current) document.getElementById('goal-plan-title')?.focus();
    focusPlan.current = false;
    if (focusTicket.current) document.getElementById(focusTicket.current)?.focus();
    focusTicket.current = '';
  }, [detail]);
  async function refresh() {
    const read = ++reading.current;
    try {
      const value = await goalCall<GoalDetail>(`/goals/${encodeURIComponent(id)}`);
      if (read !== reading.current) return;
      focusPlan.current = !!value.plan && document.activeElement?.id === 'goal-planner';
      const active = document.activeElement;
      if (active?.matches('.goal-ticket a')) {
        focusTicket.current = active.id;
        const row = value.requests.find(request => request.id === active.closest('.goal-ticket')?.getAttribute('data-ticket'));
        if (row) setFolded(current => current.filter(group => group !== ticketGroup(row, today)));
      }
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
  async function update(fields: GoalChange) {
    if (!detail) return;
    setRetry(undefined);
    setNotice('');
    setPending(true);
    try {
      const { goal } = await goalCall<{ goal: Goal }>(`/goals/${encodeURIComponent(id)}`, 'PUT', csrf, fields);
      applyGoal(goal);
      announce('Goal updated.');
    } catch (failure) {
      setRetry(fields);
      setNotice((failure as Error).message);
    } finally {
      setPending(false);
    }
  }
  const today = useClockWords(() => localDay(new Date()));
  const tickets = detail?.requests.map(request => ({ request, status: requestStatus(request), group: ticketGroup(request, today) })).sort((a, b) => compareDue(a.request.due_date, b.request.due_date)) ?? [];
  const overdue = dueWords(detail?.goal.due_date ?? undefined, !!detail?.goal.closed)?.overdue;
  const state = detail?.goal.closed ? 'Closed' : overdue ? 'Overdue' : 'Open';
  // The message is empty while a retry runs, so a second failure is read again.
  useAnnounce(failed && !pending && 'Factory could not open this goal.', 'assertive');
  useAnnounce(!failed && !detail && 'Loading goal', 'polite', 1000);
  useAnnounce(notice, 'assertive');
  return (
    <Page id="goal" className="goal-page" title={detail ? <span title={detail.goal.name}>{detail.goal.name}</span> : 'Goal'}
      back={<IconLink className="goal-back" icon="back" label="All goals" href="#goals" />}
      count={state !== 'Open' && <span className={`goal-state ${state.toLowerCase()}`}>{state}</span>}
      tools={detail?.goal.can_edit && <>
        <IconButton ref={editButton} icon={editing ? 'close' : 'edit'} label={editing ? 'Close editor' : 'Edit goal'} aria-expanded={editing} onClick={() => { setNotice(''); setRetry(undefined); setEditing((value) => !value); }} />
        <MenuButton label="More goal actions" className="page-more" menuClassName="page-more-menu">
          <button type="button" className="secondary" disabled={pending} onClick={() => void update({ closed: !detail.goal.closed })}>{detail.goal.closed ? 'Reopen goal' : 'Close goal'}</button>
          {detail.goal.can_delete && <button type="button" className="secondary danger-text" onClick={() => {
            void confirmLayer({ title: 'Delete this goal?', body: 'Its tickets stay.', action: 'Delete goal', danger: true })
              .then((ok) => { if (ok) void remove(); });
          }}>Delete goal</button>}
        </MenuButton>
      </>}
      messages={<>
        {failed && <ListError message="Factory could not open this goal. It may not exist, or you may not be able to see it." pending={pending} retry={() => void load()}/>}
        {notice && <p className="notice error" data-message="error">{notice} {retry && <button className="quiet" onClick={() => void update(retry)}>Try again</button>}</p>}
      </>}>
      {!failed && !detail && <LoadingRows/>}
      {detail && (
        <>
          {!editing && (detail.goal.can_edit ? <GoalAssignment key={detail.goal.id} goal={detail.goal} people={people} pending={pending} update={update}>
            {detail.plan === null && !detail.goal.closed && <PlannerField goal={detail.goal} people={people} agents={agents} withAgents={!!detail.can_plan_with_agents} csrf={csrf} changed={refresh}/>}
          </GoalAssignment> : <div className="goal-strip"><GoalFolder alias={detail.goal.project}/>{detail.goal.owner && ownerName(detail.goal.owner, detail.goal.owner_name)}{detail.goal.due_date && <DueLine due={detail.goal.due_date} done={detail.goal.closed}/>}</div>)}
          {!editing && detail.progress.total > 0 && <div className="goal-meter goal-progress">
            <span id="goal-progress-label">{detail.progress.done} of {detail.progress.total} done</span>
            <progress value={detail.progress.done} max={detail.progress.total} aria-labelledby="goal-progress-label"/>
            {!detail.goal.closed && <IconButton icon="plus" label="New ticket for this goal" onClick={() => onNewTicket(detail.goal)}/>}
          </div>}
          {!editing && detail.goal.description && <GoalStory detail={detail}/>}
          {editing && detail.goal.can_edit && <section className="goal-owner" aria-label="Edit goal">
            <GoalEditor csrf={csrf} goal={detail.goal} saved={(goal) => { applyGoal(goal); setEditing(false); editButton.current?.focus(); }} fail={setNotice}/>
          </section>}
          <GoalPlan goal={detail.goal} plan={detail.plan ?? null} proposals={detail.proposals ?? []} agents={agents} csrf={csrf} changed={refresh}/>
          {!tickets.length && <div className="goal-empty muted"><span>No tickets yet.</span>
            {!detail.goal.closed && <button className="page-create" aria-label="New ticket for this goal" onClick={() => onNewTicket(detail.goal)}>New ticket</button>}
          </div>}
          {groups.map(group => {
            const rows = tickets.filter(ticket => ticket.group === group);
            if (!rows.length) return null;
            const open = !folded.includes(group);
            return <section key={group} className="goal-bucket" aria-label={group}>
              <h2><button className="rows-toggle" aria-expanded={open} onClick={() => setFolded(open ? [...folded, group] : folded.filter(g => g !== group))}>
                {group} <small>{rows.length}</small><Icon name="next"/>
              </button></h2>
              {open && <ul>{rows.map(({request, status}) => {
                const readable = request.can_open ?? request.mine;
                const thread = readable && threads.find(t => t.id === request.id);
                const agent = thread && agentOf(request.id);
                const owner = request.owner_name || (thread && thread.owner_name);
                const title = request.title || (readable ? 'Untitled ticket' : "Someone else's ticket");
                return <li className="goal-ticket" data-ticket={request.id} key={request.id}>
                  <span className="ticket-state" aria-label={status.word} role="img" title={status.word}><StateMark state={status.key}/><span className="sr-only">{status.word}</span></span>
                  {readable ? <a id={'goal-ticket-' + request.id} title={title} className="goal-subject" href={'#request/' + encodeURIComponent(request.id)}>{title}</a> : <span className="goal-subject">{title}</span>}
                  <span className="goal-refs">{readable && detail.pull_requests?.filter(p => p.thread_id === request.id).map(p =>
                    <a id={'goal-pr-' + request.id + '-' + p.number} key={p.url} href={p.url} target="_blank" rel="noreferrer" title={cr.label(p.number)}>{cr.prefix}{p.number}</a>)}</span>
                  <span className="goal-day">{request.due_date ? <DueLine due={request.due_date} done={status.key === 'done'}/> : <Updated time={request.updated_at}/>}</span>
                  <span className="goal-face">{agent ? <Face name={agent} agent/> : owner && <Face name={owner}/>}</span>
                </li>;
              })}</ul>}
            </section>;
          })}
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
      <textarea id="edit-goal-description" name="description" rows={3} value={description} onChange={(event) => setDescription(event.target.value)}/>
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

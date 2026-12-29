import { useEffect, useState, type ReactNode } from 'react';
import { threadAgentLabel, type AgentChoice } from './agent-field';
import { computeHref, computeLink, useCompute } from './compute';
import { AgentName, readProfile, type Profile } from './agent-name';
import './agents-page.css';
import { useAnnounce, useAnnounceChange } from './announcer';
import { gone, useUserWork } from './user-work';
import { ConnectedAgents } from './connected-agents';
import { Face } from './face';
import { AgentHarnessSettings, useHarness, type Snapshot } from './harness-settings';
import { Icon, IconButton, IconLink } from './icons';
import { ListError, LoadingRows, Page, QuietEmpty } from './page';
import { agentHref, newAgent, unnamedAgent } from './route';
import { personWorking, requestStatus, StateMark } from './status';
import { api, type ApiError } from './api';
import { useClockWords } from './card-clock';
import { updatedAgo } from './dates';
import type { Thread } from './thread-card';
import { confirmLayer } from './layer';
import { CheckAgent, availableSetups } from './model-step';
import { ModelPicker } from './model-picker';
import { MoveAgent, NewAgent, programName, unavailable } from './new-agent';
import { plural } from './request-review';
import type { Schedule } from './schedule-card';

type State = { word: string; tone?: 'working' | 'ready' | 'waiting' };

// currentTicket is the newest ticket an agent works on now, among those the viewer may see.
const currentTicket = (agent: AgentChoice, threads: Thread[]) => threads
  .filter(thread => !personWorking(thread) && requestStatus(thread).key === 'working' && threadAgentLabel([agent], thread) === agent.label)
  .sort((a, b) => b.updated_at.localeCompare(a.updated_at))[0] as Thread | undefined;

// hasUnnamed is a server whose older Worker reports its one agent without a name. The session does not list that agent.
const hasUnnamed = (snapshot?: Snapshot) => !!snapshot?.agents?.some(agent => !agent.name);

// Only an admin's snapshot distinguishes a pending check from a failed one.
function describe(agent: AgentChoice, snapshot: Snapshot | undefined, working: boolean, failed: boolean) {
  const view = snapshot?.agents?.find(item => item.name === agent.name);
  const setups = snapshot && view ? availableSetups(snapshot, view) : [];
  const program = setups.length === 1 && snapshot?.setups ? programName(setups[0], snapshot.setups) : agent.program || view?.program;
  const hosts = view?.worker ? [view.worker] : setups.map(item => item.worker);
  const blocked = view?.settings.failure_reason === 'update_worker' ? 'update_worker' : setups.find(item => item.reason)?.reason;
  const away = view && snapshot?.setups && !setups.length;
  const state: State = failed ? { word: 'Status unavailable' }
    : working && (!view?.worker || view.ready) ? { word: 'Working', tone: 'working' }
    : (view?.ready ?? agent.ready) ? { word: 'Ready', tone: 'ready' }
    : !away && view?.settings.status === 'pending' ? { word: 'Checking', tone: 'waiting' }
    : { word: 'Not ready', tone: 'waiting' };
  const reason = state.word !== 'Not ready' ? undefined
    : view?.settings.failure_reason === 'update_worker' ? unavailable('update_worker')
    : away ? 'Away'
    : view?.settings.status === 'failed' ? 'Check failed'
    : blocked && !view?.settings.model ? unavailable(blocked) : undefined;
  return { program, hosts, state, reason, view, blocked, away };
}

const StateWord = ({ state }: { state: State }) => <span className="agent-state" data-tone={state.tone}>{state.tone === 'working' && <StateMark state="working"/>}{state.word}</span>;

const loadFailure = 'Factory could not load agents. Check your connection.';

type Props = { agents?: AgentChoice[]; threads: Thread[]; operator: boolean; csrf: string; failed: boolean; retry: () => Promise<void> };

export function AgentsGroup({ agents = [], threads, operator, csrf, failed }: Omit<Props, 'retry'>) {
  const { snapshot, problem, stale } = useHarness(csrf, undefined, operator);
  const { rows } = useCompute(operator);
  return <section aria-labelledby="agents-heading">
    <ConnectedAgents csrf={csrf}>{(own, personal, count) => <>
      <div className="people-head agent-heading"><h2 id="agents-heading" tabIndex={-1}>Agents</h2>
        {(operator || own) && <IconButton label="Add agent" icon="plus" onClick={() => { location.hash = newAgent; }}/>}
        {operator && rows && <a href={computeLink}>Compute</a>}
      </div>
      {!failed && (problem || stale)}
      {agents.length || count ? <ul className="agents-list" aria-labelledby="agents-heading">
        {agents.map(agent => {
          const { program, hosts, state } = describe(agent, snapshot, !!currentTicket(agent, threads), failed);
          const compute = hosts.map(id => rows?.find(row => row.id === id)?.name || id).join(', ');
          return <li key={agent.name}><a href={agentHref(agent.name)}>
            <Face name={agent.label} agent captioned className="agent-mark"/>
            <span className="agent-identity"><strong>{agent.label}</strong>{agent.role && <small className="agent-role">{agent.role}</small>}</span>
            <span className="agent-program">{program}</span><span className="agent-compute">{compute}</span>
            <StateWord state={state}/><Icon name="next"/>
          </a></li>;
        })}
        {personal}
      </ul> : <p className="empty">No agents yet.{snapshot && (!snapshot.setups || hasUnnamed(snapshot)) && <> <a href={agentHref('')}>Set up agent</a></>}</p>}
    </>}</ConnectedAgents>
  </section>;
}

function RemoveAgent({ agent, working, threads, schedules, csrf, retry }: Pick<Props, 'threads' | 'csrf' | 'retry'> & { agent: AgentChoice; working: boolean; schedules: Schedule[] }) {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  useAnnounce(error, 'assertive');
  async function remove() {
    const waiting = threads.filter(thread => requestStatus(thread).key === 'queued' && (thread.agent === agent.name || thread.assigned_agent === agent.name || thread.run_agent === agent.label));
    const assigned = schedules.filter(row => row.assignee?.kind === 'agent' && row.assignee.agent === agent.name);
    const left = [waiting.length && plural(waiting.length, 'waiting ticket'), assigned.length && plural(assigned.length, 'schedule')].filter(Boolean).join(' and ');
    const body = [working && agent.label + ' will finish its ticket.',
      left && `${left} ${waiting.length + assigned.length === 1 ? 'needs' : 'need'} a new assignee.`].filter(Boolean).join(' ');
    if (!await confirmLayer({ title: 'Remove ' + agent.label + '?', body: body || 'This cannot be undone.', action: 'Remove', danger: true })) return;
    setBusy(true);
    try {
      await api('/v1/harness', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ action: 'remove', agent: agent.name }) }, csrf);
    } catch (cause) {
      setError(cause instanceof TypeError ? 'Could not reach Factory. Try again.' : (cause as Error).message);
      setBusy(false);
      return;
    }
    // The agent is gone, also when the list cannot be read again now.
    await retry().catch(() => undefined);
    if (location.hash === agentHref(agent.name)) location.hash = '#users';
  }
  return <div className="agent-remove-row"><button type="button" className="danger-text agent-remove" aria-haspopup="dialog" disabled={busy} onClick={() => void remove()}>Remove agent</button>
    {error && <p className="error" data-message="error">{error}</p>}</div>;
}

const back = <IconLink className="settings-back" icon="back" label="Back to Users" href="#users"/>;

export function PersonPage({ id, threads }: { id: string; threads: Thread[] }) {
  const { work, content } = useUserWork('person', id, threads);
  return <Page id="users" title="Users" label={work?.user.name} className="settings-page agents-page agent-page" back={back}>
    <section>
      {work && <div className="agent-head">
        <Face name={work.user.name} captioned className="agent-mark person-mark"/>
        <div><h2>{work.user.name}</h2></div>
      </div>}
      {content}
    </section>
  </Page>;
}

const result = { available: 'Available', missing: 'Missing', reported: 'Reported', unknown: 'Unknown' };

const resultLifetime = 15000;
type ToolsRead = { report: Profile['capabilities']; setup?: string; until: number; late: boolean };

function ToolsAndSkills({ report, failed, loading }: { report: Profile['capabilities']; failed: boolean; loading: boolean }) {
  const [expanded, setExpanded] = useState(false);
  const items = [...(report?.items ?? [])];
  if (!failed && !report?.stale) items.sort((a, b) => Number(b.state === 'missing') - Number(a.state === 'missing'));
  const time = report?.reported_at;
  const ago = useClockWords(() => time ? updatedAgo(new Date(time)) : '');
  return <section className="agent-tools" aria-labelledby="tools-heading">
    <div className="agent-row"><h3 id="tools-heading">Tools and skills</h3>
      <span className="muted">{failed ? 'Unknown' : time ? <time dateTime={time}>{ago}</time> : report?.stale ? 'Unknown' : loading ? 'Loading' : 'Not reported'}</span>
    </div>
    {!!items.length && <ul className="agent-rows">
      {items.slice(0, expanded ? items.length : 5).map(item => {
        const state = failed || report?.stale ? 'unknown' : item.state;
        return <li className="agent-row" key={item.id}>
          <div><bdi>{item.label}</bdi> <small className="muted">{item.kind === 'tool' ? 'Tool' : 'Skill'}</small></div>
          <span data-result={state}>{result[state]}{state === 'reported' && <span className="visually-hidden"> Listed by the owner, not checked</span>}</span>
        </li>;
      })}
    </ul>}
    {items.length > 5 && <button type="button" className="quiet" aria-expanded={expanded} onClick={() => setExpanded(!expanded)}>{expanded ? 'Show fewer' : 'Show ' + (items.length - 5) + ' more'}</button>}
  </section>;
}

export function AgentPage({ id, agents = [], threads, schedules = [], operator, csrf, failed, retry, children }: Props & { id: string; schedules?: Schedule[]; children?: ReactNode }) {
  const [editing, setEditing] = useState(false);
  const { snapshot, setSnapshot, problem, stale, refresh } = useHarness(csrf, retry, operator);
  const [name, subpage] = id.split('/');
  const agent = agents.find(item => item.name === name);
  const { rows } = useCompute(operator);
  const [profile, setProfile] = useState<Profile>();
  const [profileFailed, setProfileFailed] = useState(false);
  const [read, setRead] = useState<ToolsRead>();
  const [expired, setExpired] = useState<ToolsRead>();
  const [attempt, reload] = useState(0);
  const setup = snapshot?.agents?.find(row => row.name === name);
  const place = setup && JSON.stringify([setup.worker, setup.harness]);
  const revision = setup?.profile_revision;
  const known = !!agent;
  useEffect(() => {
    if (!known || subpage) return;
    const controller = new AbortController();
    let running = false;
    const refresh = async () => {
      if (running) return;
      running = true;
      const started = performance.now();
      const done = (value?: Profile) => {
        setProfile(value);
        // Clocks can disagree. Use the Controller's remaining time, counting the whole request against it.
        const report = value?.capabilities;
        const until = started + Math.min(report?.remaining_ms ?? resultLifetime, resultLifetime);
        setRead({ report, setup: place, until, late: performance.now() >= until });
      };
      try {
        const value = await readProfile(name, controller.signal);
        if (!controller.signal.aborted) { done(value); setProfileFailed(false); }
      } catch (cause) {
        if (controller.signal.aborted) return;
        const missing = (cause as ApiError).status === 404;
        setProfileFailed(!missing || !!revision);
        if (missing) done();
      } finally { running = false; }
    };
    void refresh();
    const timer = window.setInterval(() => void refresh(), 5000);
    const focused = () => void refresh();
    window.addEventListener('focus', focused);
    return () => { controller.abort(); window.clearInterval(timer); window.removeEventListener('focus', focused); };
  }, [known, name, revision, place, subpage, attempt]);
  useEffect(() => {
    if (!read) return;
    const timer = window.setTimeout(() => setExpired(read), read.until - performance.now());
    return () => window.clearTimeout(timer);
  }, [read]);
  // A list read for another setup says nothing about this one.
  const tools = read?.setup === place ? read : undefined;
  const report = tools?.report && (tools.late || tools === expired) ? { ...tools.report, stale: true } : tools?.report;
  const ticket = agent && currentTicket(agent, threads);
  const { work, content, missing } = useUserWork('agent', known && !subpage ? name : '', threads);
  const working = work ? work.working.tickets.some(row => !personWorking(row) && requestStatus(row).key === 'working') : !!ticket;
  const facts = agent && describe(agent, snapshot, working, failed);
  const message = failed ? loadFailure : '';
  useAnnounce(message, 'assertive');
  useAnnounceChange(facts && agent && agent.label + ': ' + [facts.state.word, facts.reason].filter(Boolean).join(', '));
  const issue = failed ? <ListError message={message} retry={() => void retry()}/> : problem || stale;
  const unnamed = operator && name === unnamedAgent;
  const create = id === '+' || (unnamed && snapshot?.setups && !hasUnnamed(snapshot));
  if (create) return <Page id="agents" title="Add agent" className="settings-page agents-page agent-page" back={back}>
    {issue}
    <NewAgent operator={operator} compute={rows} snapshot={snapshot} csrf={csrf} refresh={retry}/>
  </Page>;
  const { view, state, reason, program, hosts, blocked, away } = facts ?? {};
  const movable = operator && snapshot?.move_agents && snapshot.setups && view?.worker && view.harness;
  const model = !operator && !agent?.ready ? 'Not in use'
    : (view?.settings.in_use ? view.settings.in_use.model : view?.settings.model || agent?.model) || (blocked === 'needs_model' ? 'Not chosen' : 'Harness default');
  const legacy = snapshot && (unnamed || (!view?.worker && (view?.settings.model || blocked === 'needs_model' || blocked === 'update_worker' || (!snapshot.setups && view))));
  if (unnamed || (operator && subpage === 'model' && !view?.worker)) return <Page id="agents" title={agent ? agent.label + ' · Model' : 'Model'} className="settings-page agents-page agent-page" back={agent ? <IconLink className="settings-back" icon="back" label={'Back to ' + agent.label} href={agentHref(name)}/> : back}>
    {issue}
    {!snapshot ? !issue && <LoadingRows/> : (view || unnamed) && (agent || unnamed) ? <section aria-label="AI model">
      <h2 className="visually-hidden" id="agent-title" tabIndex={-1}>{agent?.label || 'Coding agent'}</h2>
      {snapshot.setups && view ? <ModelPicker agent={view} snapshot={snapshot} csrf={csrf} refresh={refresh}/> :
        <AgentHarnessSettings csrf={csrf} snapshot={snapshot} agentName={unnamed ? '' : name} setSnapshot={setSnapshot}/>}
    </section> : <QuietEmpty>Settings unavailable</QuietEmpty>}
    {children}
  </Page>;
  return <Page id="agents" title="Agents" label={agent?.label} className="settings-page agents-page agent-page" back={back}>
    {issue}
    {!missing && profileFailed && <ListError message="Could not load this profile." retry={() => reload(attempt + 1)}/>}
    {missing ? content : !agent || !state ? !failed && <p className="empty">{gone}</p> : <>
      <section>
        <div className="agent-head">
          <Face name={agent.label} agent captioned className="agent-mark"/>
          <div><h2 id="agent-title" tabIndex={-1}>{profile?.label || agent.label}</h2>
            <span className="agent-role">{profile ? profile.role : work?.user.role ?? agent.role}</span></div>
          <StateWord state={state}/>
          {operator && <IconButton icon="edit" label="Edit agent" disabled={!snapshot || (!!revision && !profile)} aria-haspopup="dialog" onClick={() => setEditing(true)}/>}
        </div>
        {reason && <p className="muted">{reason}</p>}
        <ToolsAndSkills report={report} failed={profileFailed || !!failed} loading={!tools}/>
        {content}
        {profile?.instructions && <div className="agent-instructions"><h3>How to work</h3><div>{profile.instructions}</div></div>}
        {movable && <MoveAgent key={name} agent={view} setups={snapshot.setups!} compute={rows} csrf={csrf} refresh={refresh}/>}
        <ul className="agent-rows">
          {!movable && program && <li><div className="agent-row"><strong>Agent harness</strong><span>{!operator && profile?.program || program}</span></div></li>}
          {!operator && profile?.compute && <li><div className="agent-row"><strong>Compute</strong><span>{profile.compute}</span></div></li>}
          {!movable && !!hosts?.length && <li><div className="agent-row"><strong>Compute</strong><span>{hosts.map(host => {
            const compute = rows?.find(row => row.id === host);
            return compute ? <a key={host} href={computeHref(host)}>{compute.name || host}<Icon name="next"/></a> : <span key={host}>{host}</span>;
          })}</span></div></li>}
          <li><div className="agent-row"><strong>Model</strong><span>{view && !view.worker ? <a href={agentHref(name) + '/model'}>{model}<Icon name="next"/></a> : model}</span></div></li>
        </ul>
        {view && !view.ready && !away && !legacy && !blocked && view.settings.status !== 'pending' && <CheckAgent agent={view} csrf={csrf} onReady={retry}/>}
      </section>
      {snapshot?.setups && <RemoveAgent agent={agent} working={working} threads={threads} schedules={schedules} csrf={csrf} retry={retry}/>}
      {children}
      {editing && <AgentName agent={agent} agents={agents} profile={profile ?? agent} csrf={csrf} changed={saved => { setProfile(saved); void retry().catch(() => undefined); }} onClose={() => setEditing(false)}/>}
    </>}
  </Page>;
}

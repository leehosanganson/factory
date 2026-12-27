import { useContext, useEffect, useState, type ReactNode } from 'react';
import { threadAgentLabel, type AgentChoice } from './agent-field';
import { computeHref, computeLink, useCompute } from './compute';
import { AgentName, readProfile, type Profile } from './agent-name';
import './agents-page.css';
import { useAnnounce, useAnnounceChange } from './announcer';
import { useClockWords } from './card-clock';
import { ConnectedAgents } from './connected-agents';
import { Face } from './face';
import { FolderNames } from './folder-names';
import { AgentHarnessSettings, useHarness, type Snapshot } from './harness-settings';
import { Icon, IconButton, IconLink } from './icons';
import { ListError, LoadingRows, Page, QuietEmpty } from './page';
import { ProjectPictureMark } from './project-pictures';
import { agentHref, newAgent, unnamedAgent } from './route';
import { requestStatus, StateMark } from './status';
import { api } from './api';
import { threadLabel, updatedAgo, type Thread } from './thread-card';
import { confirmLayer } from './layer';
import { CheckAgent, availableSetups } from './model-step';
import { ModelPicker } from './model-picker';
import { NewAgent, programName, unavailable } from './new-agent';
import { plural } from './request-review';
import type { Schedule } from './schedule-card';

type State = { word: string; tone?: 'working' | 'ready' | 'waiting' };

// currentTicket is the newest ticket an agent works on now, among those the viewer may see.
const currentTicket = (agent: AgentChoice, threads: Thread[]) => threads
  .filter(thread => requestStatus(thread).key === 'working' && threadAgentLabel([agent], thread) === agent.label)
  .sort((a, b) => b.updated_at.localeCompare(a.updated_at))[0] as Thread | undefined;

// hasUnnamed is a server whose older Worker reports its one agent without a name. The session does not list that agent.
const hasUnnamed = (snapshot?: Snapshot) => !!snapshot?.agents?.some(agent => !agent.name);

// describe gives everyone the same state words. Only an admin's snapshot knows the reason an agent is not ready.
function describe(agent: AgentChoice, snapshot: Snapshot | undefined, working: boolean, failed: boolean) {
  const view = snapshot?.agents?.find(item => item.name === agent.name);
  const setups = snapshot && view ? availableSetups(snapshot, view) : [];
  const program = setups.length === 1 && snapshot?.setups ? programName(setups[0], snapshot.setups) : agent.program || view?.program;
  const hosts = view?.worker ? [view.worker] : setups.map(item => item.worker);
  const blocked = setups.find(item => item.reason)?.reason;
  const away = view && snapshot?.setups && !setups.length;
  const state: State = failed ? { word: 'Status unavailable' }
    : working ? { word: 'Working', tone: 'working' }
    : (view?.ready ?? agent.ready) ? { word: 'Ready', tone: 'ready' }
    : { word: 'Not ready', tone: 'waiting' };
  const reason = state.word !== 'Not ready' ? undefined
    : away ? 'Away'
    : view?.settings.status === 'pending' ? 'Checking'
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

// WorkRow is the ticket an agent works on now, under its project's picture.
function WorkRow({ ticket }: { ticket: Thread }) {
  const number = /^(?:ticket-)?(\d+)$/.exec(ticket.id)?.[1];
  const project = useContext(FolderNames)(ticket.project ?? '').project;
  const ago = useClockWords(() => updatedAgo(new Date(ticket.updated_at)));
  return <section aria-labelledby="agent-ticket-title">
    <h3 id="agent-ticket-title">Current ticket</h3>
    <a className="agent-work" href={`#request/${encodeURIComponent(ticket.id)}`}>
      {project && <ProjectPictureMark mark={project} size={20}/>}
      {number && <small>#{number}</small>}<span>{threadLabel(ticket)}</span><small>{ago}</small><Icon name="next"/>
    </a>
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
  return <div className="agent-remove-row"><button type="button" className="secondary agent-remove" aria-haspopup="dialog" disabled={busy} onClick={() => void remove()}>Remove agent</button>
    {error && <p className="error" data-message="error">{error}</p>}</div>;
}

const back = <IconLink className="settings-back" icon="back" label="Back to Users" href="#users"/>;

export function AgentPage({ id, agents = [], threads, schedules = [], operator, csrf, failed, retry, children }: Props & { id: string; schedules?: Schedule[]; children?: ReactNode }) {
  const [editing, setEditing] = useState(false);
  const { snapshot, setSnapshot, problem, stale, refresh } = useHarness(csrf, retry, operator);
  const [name, subpage] = id.split('/');
  const agent = agents.find(item => item.name === name);
  const { rows } = useCompute(operator);
  const [profile, setProfile] = useState<Profile>();
  const [profileFailed, setProfileFailed] = useState(false);
  const [attempt, reload] = useState(0);
  const revision = snapshot?.agents?.find(row => row.name === name)?.profile_revision;
  const known = !!agent;
  useEffect(() => {
    if (!known || subpage) return;
    const controller = new AbortController();
    readProfile(name, controller.signal).then(value => {
      if (!controller.signal.aborted) { setProfile(value); setProfileFailed(false); }
    }, cause => {
      if (!controller.signal.aborted && (cause.status !== 404 || revision)) setProfileFailed(true);
    });
    return () => controller.abort();
  }, [known, name, revision, subpage, attempt]);
  const ticket = agent && currentTicket(agent, threads);
  const facts = agent && describe(agent, snapshot, !!ticket, failed);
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
  const model = (view?.settings.in_use ? view.settings.in_use.model : view?.settings.model || agent?.model) || (blocked === 'needs_model' ? 'Not chosen' : 'Harness default');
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
    {profileFailed && <ListError message="Could not load this profile." retry={() => reload(attempt + 1)}/>}
    {!agent || !state ? !failed && <p className="empty">Factory does not know this agent.</p> : <>
      <section>
        <div className="agent-head">
          <Face name={agent.label} agent captioned className="agent-mark"/>
          <div><h2 id="agent-title" tabIndex={-1}>{profile?.label || agent.label}</h2>
            <span className="agent-role">{profile ? profile.role : agent.role}</span></div>
          <StateWord state={state}/>
          {operator && <IconButton icon="edit" label="Edit agent" disabled={!snapshot || (!!revision && !profile)} aria-haspopup="dialog" onClick={() => setEditing(true)}/>}
        </div>
        {reason && <p className="muted">{reason}</p>}
        {profile?.instructions && <div className="agent-instructions"><h3>How to work</h3><div>{profile.instructions}</div></div>}
        <ul className="agent-rows">
          {program && <li><div className="agent-row"><strong>Agent harness</strong><span>{program}</span></div></li>}
          {!!hosts?.length && <li><div className="agent-row"><strong>Compute</strong><span>{hosts.map(host => {
            const compute = rows?.find(row => row.id === host);
            return compute ? <a key={host} href={computeHref(host)}>{compute.name || host}<Icon name="next"/></a> : <span key={host}>{host}</span>;
          })}</span></div></li>}
          <li><div className="agent-row"><strong>Model</strong><span>{view && !view.worker ? <a href={agentHref(name) + '/model'}>{model}<Icon name="next"/></a> : model}</span></div></li>
        </ul>
        {view && !view.ready && !away && !legacy && !blocked && view.settings.status !== 'pending' && <CheckAgent agent={view} csrf={csrf} onReady={retry}/>}
      </section>
      {ticket && <WorkRow ticket={ticket}/>}
      {snapshot?.setups && <RemoveAgent agent={agent} working={!!ticket} threads={threads} schedules={schedules} csrf={csrf} retry={retry}/>}
      {children}
      {editing && <AgentName agent={agent} agents={agents} profile={profile ?? agent} csrf={csrf} changed={saved => { setProfile(saved); void retry().catch(() => undefined); }} onClose={() => setEditing(false)}/>}
    </>}
  </Page>;
}

import { useContext, useState, type ReactNode } from 'react';
import { threadAgentLabel, type AgentChoice } from './agent-field';
import { AgentName } from './agent-name';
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
import { agentHref, unnamedAgent } from './route';
import { requestStatus } from './status';
import { api } from './api';
import { threadLabel, updatedAgo, type Thread } from './thread-card';
import { confirmLayer } from './layer';
import { CheckAgent, availableSetups } from './model-step';
import { NewAgent, programName, unavailable } from './new-agent';
import type { Schedule } from './schedule-card';

type State = { word: string; tone?: 'working' | 'ready' | 'waiting' };

// currentTicket is the newest ticket an agent works on now, among those the viewer may see.
const currentTicket = (agent: AgentChoice, threads: Thread[]) => threads
  .filter(thread => requestStatus(thread).key === 'working' && threadAgentLabel([agent], thread) === agent.label)
  .sort((a, b) => b.updated_at.localeCompare(a.updated_at))[0] as Thread | undefined;

function describe(agent: AgentChoice, snapshot: Snapshot | undefined, working: boolean, failed: boolean) {
  const view = snapshot?.agents?.find(item => item.name === agent.name);
  const setups = snapshot && view ? availableSetups(snapshot, view) : [];
  const program = setups.length === 1 && snapshot?.setups ? programName(setups[0], snapshot.setups) : agent.program || view?.program;
  const computer = view?.worker || setups.map(item => item.worker).join(', ');
  const blocked = setups.find(item => item.reason)?.reason;
  const away = view && snapshot?.setups && !setups.length;
  const state: State = failed ? { word: 'Status unavailable' }
    : working ? { word: 'Working', tone: 'working' }
    : (view?.ready ?? agent.ready) ? { word: 'Ready', tone: 'ready' }
    : away ? { word: 'Away' }
    : view?.settings.status === 'pending' ? { word: 'Checking', tone: 'working' }
    : { word: view?.settings.status === 'failed' ? 'Check failed' : blocked && !view?.settings.model ? unavailable(blocked) : 'Not ready', tone: 'waiting' };
  return { program, computer, state, view, blocked, away };
}

const StateWord = ({ state }: { state: State }) => <span className="agent-state" data-tone={state.tone}>{state.word}</span>;

const loadFailure = 'Factory could not load agents. Check your connection.';

type Props = { agents?: AgentChoice[]; threads: Thread[]; operator: boolean; csrf: string; failed: boolean; retry: () => Promise<void> };

export function AgentsGroup({ agents = [], threads, operator, csrf, failed }: Omit<Props, 'retry'>) {
  const { snapshot, problem, stale } = useHarness(csrf, undefined, operator);
  return <section aria-labelledby="agents-heading">
    <h2 id="agents-heading">Agents</h2>
    {!failed && (problem || stale)}
    {agents.length ? <ul className="agents-list" aria-labelledby="agents-heading">
      {agents.map(agent => {
        const { program, computer, state } = describe(agent, snapshot, !!currentTicket(agent, threads), failed);
        return <li key={agent.name}><a href={agentHref(agent.name)}>
          <Face name={agent.label} agent captioned className="agent-mark"/>
          <strong>{agent.label}</strong>
          <span className="agent-program">{[program, computer].filter(Boolean).join(' · ')}</span>
          <StateWord state={state}/><Icon name="next"/>
        </a></li>;
      })}
    </ul> : <p className="empty">No agents yet.{snapshot && !snapshot.setups && <> <a href={agentHref('')}>Set up agent</a></>}</p>}
    <ConnectedAgents csrf={csrf}/>
  </section>;
}

// WorkRow is the ticket an agent works on now, under its project's picture.
function WorkRow({ ticket }: { ticket: Thread }) {
  const project = useContext(FolderNames)(ticket.project ?? '').project;
  const ago = useClockWords(() => updatedAgo(new Date(ticket.updated_at)));
  return <section aria-labelledby="agent-ticket-title">
    <h3 id="agent-ticket-title">Current ticket</h3>
    <a className="agent-work" href={`#request/${encodeURIComponent(ticket.id)}`}>
      {project && <ProjectPictureMark mark={project} size={20}/>}
      <span>{threadLabel(ticket)}</span><small>{ago}</small><Icon name="next"/>
    </a>
  </section>;
}

function RemoveAgent({ agent, threads, schedules, csrf, retry }: Pick<Props, 'threads' | 'csrf' | 'retry'> & { agent: AgentChoice; schedules: Schedule[] }) {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  useAnnounce(error, 'assertive');
  async function remove() {
    const waiting = threads.filter(thread => requestStatus(thread).key === 'queued' && (thread.agent === agent.name || thread.assigned_agent === agent.name || thread.run_agent === agent.label));
    // The schedule list has IDs and assignees. A task title is private to its definition.
    const assigned = schedules.filter(row => row.assignee?.kind === 'agent' && row.assignee.agent === agent.name);
    const body = [waiting.length && 'Waiting tickets: ' + waiting.map(thread => threadLabel(thread)).join(', '),
      assigned.length && 'Schedules: ' + assigned.map(row => row.id).join(', ')].filter(Boolean).join('. ');
    if (!await confirmLayer({ title: 'Remove ' + agent.label + '?', body: body || 'This cannot be undone.', action: 'Remove', danger: true })) return;
    setBusy(true);
    try {
      await api('/v1/harness', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ action: 'remove', agent: agent.name }) }, csrf);
      await retry();
      if (location.hash === agentHref(agent.name)) location.hash = '#teammates';
    } catch (cause) {
      setError(cause instanceof TypeError ? 'Could not reach Factory. Try again.' : (cause as Error).message);
      setBusy(false);
    }
  }
  return <div><button type="button" className="secondary agent-remove" aria-haspopup="dialog" disabled={busy} onClick={() => void remove()}>Remove agent</button>
    {error && <p className="error" data-message="error">{error}</p>}</div>;
}

const back = <IconLink className="settings-back" icon="back" label="Back to Teammates" href="#teammates"/>;

export function AgentPage({ id, agents = [], threads, schedules = [], operator, csrf, failed, retry, children }: Props & { id: string; schedules?: Schedule[]; children?: ReactNode }) {
  const [editing, setEditing] = useState(false);
  const { snapshot, setSnapshot, problem, stale } = useHarness(csrf, retry, operator);
  const [name, subpage] = id.split('/');
  const agent = agents.find(item => item.name === name);
  const ticket = agent && currentTicket(agent, threads);
  const facts = agent && describe(agent, snapshot, !!ticket, failed);
  const message = failed ? loadFailure : '';
  useAnnounce(message, 'assertive');
  useAnnounceChange(facts && agent && agent.label + ': ' + facts.state.word);
  const issue = failed ? <ListError message={message} retry={() => void retry()}/> : problem || stale;
  const unnamed = operator && name === unnamedAgent;
  const create = operator && (id === '+' || (unnamed && snapshot?.setups));
  if (create) return <Page id="agents" title="New agent" className="settings-page agents-page" back={back}>
    {issue}
    {!snapshot ? !issue && <LoadingRows/> : snapshot.setups ? <NewAgent setups={snapshot.setups} csrf={csrf} refresh={retry}/> : <QuietEmpty>Update Factory to add agents.</QuietEmpty>}
  </Page>;
  const { view, state, program, computer, blocked, away } = facts ?? {};
  const legacy = snapshot && !view?.worker && (view?.settings.model || blocked === 'needs_model' || blocked === 'update_worker' || (!snapshot.setups && (unnamed || view)));
  if (unnamed || (operator && subpage === 'model')) return <Page id="agents" title="Teammates" className="settings-page agents-page" back={agent ? <IconLink className="settings-back" icon="back" label={'Back to ' + agent.label} href={agentHref(name)}/> : back}>
    {issue}
    {!snapshot ? !issue && <LoadingRows/> : legacy && (agent || unnamed) ? <section aria-label="AI model">
      <h2 id="agent-title" tabIndex={-1}>{agent?.label || 'Coding agent'}</h2>
      <AgentHarnessSettings csrf={csrf} snapshot={snapshot} agentName={unnamed ? '' : name} setSnapshot={setSnapshot}/>
    </section> : <QuietEmpty>Settings unavailable</QuietEmpty>}
    {children}
  </Page>;
  return <Page id="agents" title="Teammates" label={agent?.label} className="settings-page agents-page agent-page" back={back}>
    {issue}
    {!agent || !state ? <p className="empty">Factory does not know this agent.</p> : <>
      <section>
        <div className="agent-head">
          <Face name={agent.label} agent captioned className="agent-mark"/>
          <div><h2 id="agent-title" tabIndex={-1}>{agent.label}</h2><StateWord state={state}/></div>
          {operator && <IconButton icon="edit" label="Edit agent" aria-haspopup="dialog" onClick={() => setEditing(true)}/>}
        </div>
        <ul className="agent-rows">
          {program && <li><div className="agent-row"><strong>Program</strong><span>{program}</span></div></li>}
          {computer && <li><div className="agent-row"><strong>Computer</strong><span>{computer}</span></div></li>}
        </ul>
        {view && !view.ready && !away && !legacy && !blocked && view.settings.status !== 'pending' && <CheckAgent agent={view} csrf={csrf} onReady={retry}/>}
        {legacy && <a className="agent-settings-link" href={agentHref(name) + '/model'}>Model settings</a>}
      </section>
      {ticket && <WorkRow ticket={ticket}/>}
      {snapshot?.setups && <RemoveAgent agent={agent} threads={threads} schedules={schedules} csrf={csrf} retry={retry}/>}
      {children}
      {editing && <AgentName agent={agent} agents={agents} csrf={csrf} changed={retry} onClose={() => setEditing(false)}/>}
    </>}
  </Page>;
}

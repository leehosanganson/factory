import { useContext, useEffect, useRef, useState, type ReactNode } from 'react';
import { threadAgentLabel, type AgentChoice } from './agent-field';
import { AgentName } from './agent-name';
import './agents-page.css';
import { useAnnounce } from './announcer';
import { useClockWords } from './card-clock';
import { ConnectedAgents } from './connected-agents';
import { Face } from './face';
import { FolderNames } from './folder-names';
import { AgentHarnessSettings, savedDate, scopeView, serviceLabel, useHarness } from './harness-settings';
import { Icon, IconButton, IconLink } from './icons';
import { ListError, Page } from './page';
import { ProjectPictureMark } from './project-pictures';
import { agentHref, unnamedAgent } from './route';
import { requestStatus } from './status';
import { threadLabel, updatedAgo, type Thread } from './thread-card';

type State = { word: string; tone?: 'working' | 'ready' | 'waiting' };

// currentTicket is the newest ticket an agent works on now, among those the viewer may see.
const currentTicket = (agent: AgentChoice, threads: Thread[]) => threads
  .filter(thread => requestStatus(thread).key === 'working' && threadAgentLabel([agent], thread) === agent.label)
  .sort((a, b) => b.updated_at.localeCompare(a.updated_at))[0] as Thread | undefined;

// agentState is unknown while Factory cannot be read, so an old state is never shown as the current one.
const agentState = (ready: boolean, working: boolean, failed: boolean): State => failed ? { word: 'Status unavailable' }
  : working ? { word: 'Working', tone: 'working' } : ready ? { word: 'Ready', tone: 'ready' } : { word: 'Not ready', tone: 'waiting' };

const StateWord = ({ state }: { state: State }) => <span className="agent-state" data-tone={state.tone}>{state.word}</span>;

const loadFailure = 'Factory could not load agents. Check your connection.';

type Props = { agents?: AgentChoice[]; threads: Thread[]; operator: boolean; csrf: string; failed: boolean; retry: () => Promise<void> };

// AgentsPage lists the agents for everyone, and the ones a person connected themselves. failed means the last read of the
// session did not work, so whether an agent is ready is no longer known.
export function AgentsPage({ agents = [], threads, operator, csrf, failed, retry }: Props) {
  const message = failed ? loadFailure : '';
  useAnnounce(message, 'assertive');
  return <Page id="agents" title="Agents" className="settings-page agents-page" back={operator && <IconLink className="settings-back" icon="back" label="Back to Settings" href="#settings" />}>
    {failed && <ListError message={message} retry={() => void retry()}/>}
    {agents.length ? <ul className="agents-list" aria-labelledby="agents-title">
      {agents.map(agent => <li key={agent.name}><a href={agentHref(agent.name)}>
        <Face name={agent.label} agent captioned className="agent-mark"/>
        <strong>{agent.label}</strong>
        <span className="agent-model">{agent.model || 'No model'}</span>
        <StateWord state={agentState(agent.ready, !!currentTicket(agent, threads), failed)}/>
        <Icon name="next"/>
      </a></li>)}
    </ul> : <p className="empty">Factory does not know of any agents yet.{operator && <> <a href={agentHref(unnamedAgent)}>Choose an AI model</a></>}</p>}
    <ConnectedAgents csrf={csrf}/>
  </Page>;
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

function Row({ name, children, ...press }: { name: string; children: ReactNode } & ({ expanded: boolean; onPress: () => void } | object)) {
  const inside = <><strong>{name}</strong><span>{children}</span></>;
  return <li>{'onPress' in press
    ? <button type="button" className="agent-row" aria-expanded={press.expanded} onClick={press.onPress}>{inside}<Icon name={press.expanded ? 'chevronUp' : 'chevronDown'}/></button>
    : <div className="agent-row">{inside}</div>}</li>;
}

const Model = ({ service, model }: { service?: string; model?: string }) =>
  <>{service && <span className="muted">{service}</span>} {model || (service ? 'No model' : 'Not chosen')}</>;

// Facts are the settings an agent has for everyone. The computer it runs on is known only by an ID, which is not shown.
function Facts({ agent, model, after }: { agent?: AgentChoice; model: ReactNode; after?: ReactNode }) {
  return <ul className="agent-rows">
    {agent?.program && <Row name="Program">{agent.program}</Row>}
    {agent?.isolation && <Row name="Sandbox">{agent.isolation === 'sandbox' ? 'On' : 'Off'}</Row>}
    {model}
    {after}
  </ul>;
}

// AgentSettings is the admin's half of an agent's page: the model it runs on and the key for it.
function AgentSettings({ agent, id, csrf, refresh, failed }: { agent?: AgentChoice; id: string; csrf: string; refresh: () => Promise<void>; failed: boolean }) {
  const { snapshot, setSnapshot, problem, stale } = useHarness(csrf, refresh);
  // Someone with nothing to choose from yet sees the form at once. After that it opens and closes only when asked.
  const [open, setOpen] = useState<boolean>();
  const [toKey, setToKey] = useState(false);
  const form = useRef<HTMLElement>(null);
  const name = id === unnamedAgent ? '' : id;
  const reported = snapshot?.agents?.find(item => item.name === name);
  const settings = snapshot && (reported || !name) ? scopeView(snapshot, name) : undefined;
  const needed = settings && !(settings.settings.confirmed && (reported?.ready ?? settings.execution_ready));
  // Set while rendering, so the form comes with the page and a quick press on Model does not close it.
  if (open === undefined && needed !== undefined) setOpen(needed);
  // The Worker's first report names the agent, which then gets an address of its own.
  const named = !name && !!snapshot?.agents?.some(item => item.name);
  const ready = reported?.ready;
  useEffect(() => { if (named || ready !== undefined) void refresh(); }, [named, ready, refresh]);
  useEffect(() => { if (open && toKey) form.current?.querySelector<HTMLInputElement>('#harness-api-key')?.focus(); }, [open, toKey]);
  // While the whole page could not load, it says so once.
  if (problem) return failed ? null : problem;
  if (!snapshot || !settings) return <Facts agent={agent} model={<Row name="Model"><Model service={agent?.service_label} model={agent?.model}/></Row>}/>;
  const { provider, model } = settings.settings;
  const key = settings.saved_keys?.find(item => item.provider === provider);
  const takesKey = settings.api_key_providers?.includes(provider);
  const press = (forKey: boolean) => { setToKey(forKey); setOpen(value => !value); };
  return <>
    <Facts agent={agent}
      model={<>
        <Row name="Model" expanded={!!open} onPress={() => press(false)}><Model service={provider && serviceLabel(provider)} model={model}/></Row>
        {open && <li className="agent-model-form"><section ref={form} aria-label="AI model"><AgentHarnessSettings csrf={csrf} snapshot={snapshot} agentName={name} setSnapshot={setSnapshot}/></section></li>}
      </>}
      // The open form has the key's own box.
      after={!open && takesKey ? <Row name="API key" expanded={false} onPress={() => press(true)}>{key ? `Saved ${savedDate(new Date(key.saved_at))}` : settings.signed_in ? 'Signed in' : 'None'}</Row>
        : settings.signed_in && !takesKey && <Row name="API key">Signed in</Row>}/>
    {!failed && stale}
  </>;
}

// AgentPage is one agent's own page: what it works on, then what it runs on. Only the admin can change it.
export function AgentPage({ id, agents = [], threads, operator, csrf, failed, retry, children }: Props & { id: string; children?: ReactNode }) {
  const [editing, setEditing] = useState(false);
  const edit = useRef<HTMLButtonElement>(null);
  const agent = agents.find(item => item.name === id);
  const message = failed ? loadFailure : '';
  useAnnounce(message, 'assertive');
  const ticket = agent && currentTicket(agent, threads);
  const name = agent?.label ?? 'Coding agent';
  const known = agent || (operator && id === unnamedAgent);
  return <Page id="agents" title="Agents" label={known ? name : undefined} className="settings-page agents-page agent-page" back={<IconLink className="settings-back" icon="back" label="Back to Agents" href="#agents" />}>
    {failed && <ListError message={message} retry={() => void retry()}/>}
    {!known ? <p className="empty">Factory does not know this agent.</p> : <>
      <div className="agent-head">
        <Face name={name} agent captioned className="agent-mark"/>
        <div><h2 id="agent-title" tabIndex={-1}>{name}</h2><StateWord state={agentState(!!agent?.ready, !!ticket, failed)}/></div>
        {operator && agent && <IconButton ref={edit} icon="edit" label="Edit agent" aria-haspopup="dialog" onClick={() => setEditing(true)}/>}
      </div>
      {ticket && <WorkRow ticket={ticket}/>}
      <section aria-label="Settings">
        {operator ? <AgentSettings key={id} agent={agent} id={id} csrf={csrf} refresh={retry} failed={failed}/>
          : <Facts agent={agent} model={<Row name="Model"><Model service={agent!.service_label} model={agent!.model}/></Row>}/>}
      </section>
      {children}
    </>}
    {editing && agent && <AgentName agent={agent} agents={agents} csrf={csrf} changed={retry} onClose={() => setEditing(false)}/>}
  </Page>;
}

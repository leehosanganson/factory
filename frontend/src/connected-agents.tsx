import { useEffect, useRef, useState, type ReactNode } from 'react';
import { announce, useAnnounce } from './announcer';
import { useClockWords } from './card-clock';
import { CommandLine } from './command-line';
import { saveSettingsDraft, settingsDraft } from './draft-storage';
import { Face } from './face';
import { Icon, IconButton } from './icons';
import { ListError } from './page';
import { updatedAgo } from './thread-card';
import './connected-agents.css';

type Agent = { id: string; name: string; created_at: string; last_used_at?: string };

const base = '/ui/api/v1/account/agents';
const failure = 'Factory could not load your connected agents. Check your connection.';

const connectCommand = (key: string) => `claude mcp add --transport http factory ${window.location.origin}/ui/api/mcp --header "Authorization: Bearer ${key}"`;

function LastUsed({ at }: { at?: string }) {
  const words = useClockWords(() => at ? updatedAgo(new Date(at)) : 'Not used yet');
  return <span className="muted" title={at && new Date(at).toLocaleString()}>{at && <span className="sr-only">Last used </span>}{words}</span>;
}

async function call(path: string, csrf: string, body: object): Promise<{ status: number; reply: { agent?: Agent; key?: string; error?: { message?: string } } | null }> {
  const response = await fetch(path, { method: 'POST', headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': csrf }, body: JSON.stringify(body) });
  return { status: response.status, reply: await response.json().catch(() => null) };
}

// ConnectedAgents lets the signed-in person give an AI agent on their own computer a key to Factory, and take it back.
// It is not there on a server, or for a sign-in, that cannot keep such a key.
export function ConnectedAgents({ csrf, children, adding = false }: { csrf: string; adding?: boolean; children: (available: boolean, content: ReactNode, count: number) => ReactNode }) {
  const [agents, setAgents] = useState<Agent[]>();
  const [loadError, setLoadError] = useState('');
  const [attempt, setAttempt] = useState(0);
  const [name, setName] = useState(() => settingsDraft('personal', { name: '' }).name);
  const [busy, setBusy] = useState('');
  const [error, setError] = useState('');
  const [listError, setListError] = useState('');
  const [made, setMade] = useState<{ agent: Agent; key: string }>();
  const [removing, setRemoving] = useState('');
  const panel = useRef<HTMLElement>(null);
  const field = useRef<HTMLInputElement>(null);
  const confirm = useRef<HTMLButtonElement>(null);
  useAnnounce(loadError, 'assertive');

  const connected = !!agents?.find(agent => agent.id === made?.agent.id)?.last_used_at;
  const waiting = !!made && !connected;
  useAnnounce(connected && `${made?.agent.name} is connected`);
  useEffect(() => {
    const controller = new AbortController();
    async function read() {
      try {
        const response = await fetch(base, { credentials: 'same-origin', cache: 'no-store', signal: controller.signal });
        if (response.ok) {
          const list: { agents: Agent[] } = await response.json();
          if (controller.signal.aborted) return;
          setAgents(list.agents);
          setLoadError('');
          return;
        }
        const code = (await response.json().catch(() => null))?.error?.code;
        if (code === 'durable_store_required' || code === 'account_required' || response.status === 401) return;
        throw new Error(code);
      } catch {
        // While the page waits for the first call, one missed answer is no news.
        if (!controller.signal.aborted && !waiting) setLoadError(failure);
      }
    }
    void read();
    const timer = waiting ? setInterval(() => { if (!document.hidden) void read(); }, 3000) : undefined;
    return () => { controller.abort(); clearInterval(timer); };
  }, [attempt, waiting]);
  useEffect(() => { if (made) panel.current?.focus(); }, [made]);
  useEffect(() => { if (removing) confirm.current?.focus(); }, [removing]);

  async function connect() {
    if (busy) return;
    setBusy('connect');
    setError('');
    try {
      const { status, reply } = await call(base, csrf, { name: name.trim() });
      if (status === 201 && reply?.agent && reply.key) {
        const agent = reply.agent;
        setAgents(list => [...list ?? [], agent]);
        setMade({ agent, key: reply.key });
        saveSettingsDraft('personal');
        setName('');
        return;
      }
      throw new Error(reply?.error?.message);
    } catch (caught) {
      const message = caught instanceof Error && !(caught instanceof TypeError) && caught.message || 'The agent was not connected. Try again.';
      setError(message);
      announce(message, 'assertive');
    } finally {
      setBusy('');
    }
  }

  async function disconnect(agent: Agent) {
    if (busy) return;
    setBusy(agent.id);
    setListError('');
    try {
      const { status, reply } = await call(`${base}/remove`, csrf, { id: agent.id });
      if (status !== 200) throw new Error(reply?.error?.message);
      setAgents(list => list?.filter(({ id }) => id !== agent.id));
      if (made?.agent.id === agent.id) setMade(undefined);
      setRemoving('');
      announce(`${agent.name} is disconnected`);

    } catch {
      const message = `${agent.name} is still connected. Try again.`;
      setListError(message);
      announce(message, 'assertive');
    } finally {
      setBusy('');
    }
  }

  const problem = loadError && <ListError message={loadError} retry={() => { setLoadError(''); setAttempt(attempt + 1); }}/>;
  const rows = agents && <>
      {agents.map(agent => <li className="personal-row" key={agent.id}>
        <Face name={agent.name} className="agent-mark" agent captioned/>
        <span className="connected-agent-name"><strong><bdi>{agent.name}</bdi></strong><small className="agent-role">Only you</small></span>
        <span className="agent-program">Runs as you</span><LastUsed at={agent.last_used_at}/>
        {removing === agent.id ? <span className="connected-agent-confirm" role="group" aria-label={`Disconnect ${agent.name}`}>
          <button type="button" className="danger" ref={confirm} aria-disabled={!!busy} onClick={() => void disconnect(agent)}>{busy === agent.id ? 'Disconnecting…' : 'Disconnect'}</button>
          <button type="button" className="secondary" aria-disabled={!!busy} onClick={() => { if (!busy) { setRemoving(''); setListError(''); } }}>Keep</button>
        </span> : <IconButton icon="trash" label={`Disconnect ${agent.name}`} title={`Disconnect ${agent.name}`} onClick={() => { setListError(''); setRemoving(agent.id); }}/>}
      </li>)}
  </>;
  const form = made ? <section className="connected-agent-key" ref={panel} tabIndex={-1} aria-labelledby="connected-agent-key-title">
      <h3 id="connected-agent-key-title">{connected ? <><Icon name="checkCircle"/><bdi>{made.agent.name}</bdi> is connected</> : <>Run this where <bdi>{made.agent.name}</bdi> works</>}</h3>
      {!connected && <>
        <p className="muted">Waiting for the first call…</p>
        <CommandLine what="connect command">{connectCommand(made.key)}</CommandLine>
        <details>
          <summary>Not Claude Code?</summary>
          <dl>
            <dt>Address (MCP over HTTP)</dt><dd><CommandLine what="address">{`${window.location.origin}/ui/api/mcp`}</CommandLine></dd>
            <dt>Authorization header</dt><dd><CommandLine what="header">{`Bearer ${made.key}`}</CommandLine></dd>
          </dl>
        </details>
        <p className="shown-once"><Icon name="lock"/>Shown only once. It works as you, so keep it private.</p>
      </>}
      <button type="button" className={connected ? undefined : 'secondary'} onClick={() => { location.hash = '#users'; }}>Done</button>
    </section> : <form className="new-agent-form" onSubmit={event => { event.preventDefault(); void connect(); }} noValidate>
      <label>Name<input id="connected-agent-new" ref={field} value={name} readOnly={!!busy} maxLength={40} placeholder="Release bot" autoComplete="off" onChange={event => {
        setName(event.target.value); saveSettingsDraft('personal', { name: event.target.value }); setError('');
      }} aria-invalid={!!error} aria-describedby={error ? 'connected-agent-error' : undefined}/></label>
      <ul className="agent-rows">
        <li className="agent-row"><strong>Access</strong><span>Only you</span></li>
        <li className="agent-row"><strong>Acts as</strong><span>You</span></li>
        <li className="agent-row"><strong>Ticket assignment</strong><span>Unavailable</span></li>
      </ul>
      <div className="confirm-layer-actions"><button type="button" className="secondary" onClick={() => { saveSettingsDraft('personal'); location.hash = '#users'; }}>Cancel</button>
        <button type="submit" disabled={!!busy || !name.trim()}>{busy === 'connect' ? 'Connecting…' : 'Get command'}</button></div>
      {error && <p className="entry-field-error" id="connected-agent-error" data-message="error">{error}</p>}
    </form>;
  return <>{problem}{children(!!agents, adding ? form : rows, agents?.length ?? 0)}
    {listError && <p className="entry-field-error" data-message="error">{listError}</p>}
  </>;
}

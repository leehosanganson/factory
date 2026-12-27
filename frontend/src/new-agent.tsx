import { useState } from 'react';
import { useAnnounce } from './announcer';
import { api } from './api';
import { Face } from './face';
import type { AgentView, Setup } from './harness-settings';
import { QuietEmpty } from './page';
import { agentHref } from './route';

const key = (setup: Setup) => `${setup.worker}/${setup.harness}`;
const compare = (a: string, b: string) => a < b ? -1 : a > b ? 1 : 0;
const guide = 'https://github.com/leehosanganson/factory/blob/main/docs/features/rest-worker.md#standalone-http-worker';
// unavailable says what to do about a program that no agent can be made of. "There" is the computer named beside it.
export const unavailable = (reason: string) => reason === 'update_worker' ? 'Update Factory there' : reason === 'needs_model' ? 'Choose a model' : 'Unavailable';

export function programName(setup: Setup, setups: Setup[]) {
  const same = setups.some(other => other.worker === setup.worker && other.program === setup.program && other.harness !== setup.harness);
  return same ? `${setup.program} · ${setup.harness}` : setup.program;
}

// The model of a program that needs one is chosen on the page of the agent that its computer offers by itself.
function Reason({ setup, agent }: { setup: Setup; agent?: AgentView }) {
  const words = unavailable(setup.reason!);
  if (setup.reason === 'needs_model' && agent) return <a className="agent-state" data-tone="waiting" href={agentHref(agent.name) + '/model'}>{words}</a>;
  return <span className="agent-state" data-tone="waiting">{setup.reason === 'needs_model' ? 'Pick another program' : words}</span>;
}

export function NewAgent({ setups, agents = [], csrf, refresh }: { setups: Setup[]; agents?: AgentView[]; csrf: string; refresh: () => Promise<void> }) {
  const [name, rename] = useState('');
  const [choice, choose] = useState<Setup>();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  useAnnounce(error, 'assertive');
  // A new report can reorder the list or drop a program. Never silently switch a choice to another computer: one that went
  // away keeps its row, in the server's order, until the person picks another.
  const rows = choice && !setups.some(item => key(item) === key(choice))
    ? [...setups, { ...choice, reason: 'gone' }].sort((a, b) => compare(a.worker, b.worker) || compare(a.harness, b.harness)) : setups;
  const selected = choice ? rows.find(item => key(item) === key(choice)) : setups.find(item => !item.reason);
  useAnnounce(selected?.reason && `${programName(selected, rows)}: ${unavailable(selected.reason)}`);
  if (!rows.length) return <QuietEmpty>No computer connected<a className="setup-primary" href={guide} target="_blank" rel="noopener noreferrer">Connect a computer</a></QuietEmpty>;
  async function add() {
    if (!selected || selected.reason || !name.trim() || busy) return;
    setBusy(true);
    setError('');
    const hash = location.hash;
    let agent: AgentView;
    try {
      const body = { action: 'create', worker: selected.worker, harness: selected.harness, name: name.trim() };
      agent = await api<AgentView>('/v1/harness', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) }, csrf);
    } catch (cause) {
      setError(cause instanceof TypeError ? 'Could not reach Factory. Try again.' : (cause as Error).message);
      setBusy(false);
      return;
    }
    // The agent exists, also when the list cannot be read again now. A second try would make another one.
    await refresh().catch(() => undefined);
    if (location.hash === hash) location.hash = agentHref(agent.name);
  }
  return <form className="new-agent-form" onSubmit={event => { event.preventDefault(); void add(); }}>
    <fieldset><legend>Program</legend>
      {rows.map(item => <label key={key(item)} className="program-option">
        <input type="radio" name="program" disabled={!!item.reason || busy} checked={item === selected} onChange={() => { choose(item); setError(''); }}/>
        <span>{programName(item, rows)}</span><small>{item.worker}</small>
        {item.reason && <Reason setup={item} agent={agents.find(({ worker, name }) => !worker && name === item.harness)}/>}
      </label>)}
    </fieldset>
    {selected && <div className="new-agent-name"><label htmlFor="new-agent-name">Name</label>
      <span><input id="new-agent-name" required autoComplete="off" value={name} readOnly={busy} maxLength={40} aria-invalid={!!error} aria-describedby={error ? 'create-error' : undefined}
        onChange={event => { rename(event.target.value); choose(choice ?? selected); setError(''); }}/>
        {name.trim() && <Face className="agent-mark" agent captioned name={name.trim()}/>}
      </span>
    </div>}
    {error && <p id="create-error" className="error" data-message="error">{error}</p>}
    {selected && <button disabled={busy || !!selected.reason || !name.trim()}>Add agent</button>}
  </form>;
}

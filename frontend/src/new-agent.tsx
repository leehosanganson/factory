import { useState } from 'react';
import { useAnnounce } from './announcer';
import { api } from './api';
import { Face } from './face';
import type { AgentView, Setup } from './harness-settings';
import { QuietEmpty } from './page';
import { agentHref } from './route';

const key = (setup: Setup) => `${setup.worker}/${setup.harness}`;
const guide = 'https://github.com/leehosanganson/factory/blob/main/docs/features/rest-worker.md#standalone-http-worker';
export const unavailable = (reason: string) => reason === 'update_worker' ? 'Update helper' : reason === 'needs_model' ? 'Needs a model' : 'Unavailable';

export function programName(setup: Setup, setups: Setup[]) {
  const same = setups.some(other => other.worker === setup.worker && other.program === setup.program && other.harness !== setup.harness);
  return same ? `${setup.program} · ${setup.harness}` : setup.program;
}

export function NewAgent({ setups, csrf, refresh }: { setups: Setup[]; csrf: string; refresh: () => Promise<void> }) {
  const [name, rename] = useState('');
  const [choice, choose] = useState<string>();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  useAnnounce(error, 'assertive');
  if (!setups.length) return <QuietEmpty>No computer connected<a className="setup-primary" href={guide} target="_blank" rel="noopener noreferrer">Connect a computer</a></QuietEmpty>;
  // A new report can reorder the list. Never silently switch a choice to another computer.
  const selected = setups.find(item => !item.reason && (!choice || key(item) === choice));
  async function add() {
    if (!selected || !name.trim() || busy) return;
    setBusy(true);
    setError('');
    const hash = location.hash;
    try {
      const body = { action: 'create', worker: selected.worker, harness: selected.harness, name: name.trim() };
      const agent = await api<AgentView>('/v1/harness', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) }, csrf);
      await refresh();
      if (location.hash === hash) location.hash = agentHref(agent.name);
    } catch (cause) {
      setError(cause instanceof TypeError ? 'Could not reach Factory. Try again.' : (cause as Error).message);
      setBusy(false);
    }
  }
  return <form className="new-agent-form" onSubmit={event => { event.preventDefault(); void add(); }}>
    <fieldset><legend>Program</legend>
      {setups.map(item => <label key={key(item)} className="program-option">
        <input type="radio" name="program" disabled={!!item.reason || busy} checked={item === selected} onChange={() => { choose(key(item)); setError(''); }}/>
        <span>{programName(item, setups)}</span><small>{item.worker}</small>
        {item.reason && <span className="agent-state" data-tone="waiting">{unavailable(item.reason)}</span>}
      </label>)}
    </fieldset>
    {selected && <div className="new-agent-name"><label htmlFor="new-agent-name">Name</label>
      <span><input id="new-agent-name" required autoComplete="off" value={name} readOnly={busy} maxLength={40} aria-invalid={!!error} aria-describedby={error ? 'create-error' : undefined}
        onChange={event => { rename(event.target.value); choose(key(selected)); setError(''); }}/>
        {name.trim() && <Face className="agent-mark" agent captioned name={name.trim()}/>}
      </span>
    </div>}
    {error && <p id="create-error" className="error" data-message="error">{error}</p>}
    {selected && <button disabled={busy || !name.trim()}>Add agent</button>}
  </form>;
}

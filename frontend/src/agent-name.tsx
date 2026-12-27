import { useRef, useState } from 'react';
import type { AgentChoice } from './agent-field';
import { useAnnounce } from './announcer';
import { api } from './api';
import { Face } from './face';
import { agentMarks } from './face-initials';
import { Sheet } from './layer';

// AgentName is where the admin names an agent. An empty name gives the agent its default name back, and empty initials
// the letters of its name.
export function AgentName({ agent, agents, csrf, changed, onClose }: { agent: AgentChoice; agents: AgentChoice[]; csrf: string; changed: () => Promise<void>; onClose: () => void }) {
  const usual = agent.default_label || agent.program || agent.name;
  const [name, setName] = useState(agent.label);
  const [initials, setInitials] = useState(agent.initials ?? '');
  const [error, setError] = useState('');
  const [busy, setBusy] = useState(false);
  const field = useRef<HTMLInputElement>(null);
  useAnnounce(error, 'assertive');
  const label = name.trim() || usual;
  // The letters stand beside those of the other agents, so the mark shown here is the one every page will show.
  const mark = (own: string) => agentMarks([...agents.filter(item => item.name !== agent.name), { label, initials: own }]).get(label);
  async function save() {
    if (busy) return;
    setBusy(true);
    setError('');
    try {
      await api('/v1/harness', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ action: 'name', agent: agent.name, name: name.trim(), initials: initials.trim() }) }, csrf);
      await changed();
      onClose();
    } catch (cause) {
      setError(cause instanceof TypeError ? 'Could not reach Factory. Check your connection, then try again.' : (cause as Error).message);
      setBusy(false);
    }
  }
  return <Sheet open onClose={onClose} className="request-composer agent-name-form" labelledBy="agent-name-title" initialFocus={() => field.current}>
    <h2 id="agent-name-title">Edit agent</h2>
    <form noValidate autoComplete="off" onSubmit={event => { event.preventDefault(); void save(); }}>
      <div className="agent-name-fields">
        <Face name={label} initials={mark(initials.trim().toUpperCase())} agent captioned className="agent-mark"/>
        <label>Name<input ref={field} type="text" value={name} maxLength={40} placeholder={usual} aria-describedby={error ? 'agent-name-error' : undefined}
          onChange={event => { setName(event.target.value); setError(''); }}/></label>
        <label>Initials<input type="text" value={initials} maxLength={2} placeholder={mark('')} aria-describedby={error ? 'agent-name-error' : undefined}
          onChange={event => { setInitials(event.target.value); setError(''); }}/></label>
      </div>
      {error && <p id="agent-name-error" className="error" data-message="error">{error}</p>}
      <div className="confirm-layer-actions">
        <button type="button" className="secondary" onClick={onClose}>Cancel</button>
        <button type="submit" aria-disabled={busy}>Save</button>
      </div>
    </form>
  </Sheet>;
}

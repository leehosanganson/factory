import { useRef, useState } from 'react';
import type { AgentChoice } from './agent-field';
import { useAnnounce } from './announcer';
import { api, type ApiError } from './api';
import { settingsDraft, saveSettingsDraft } from './draft-storage';
import { Face } from './face';
import { agentMarks } from './face-initials';
import { Sheet } from './layer';

export type CapabilityReport = {
  reported_at?: string;
  remaining_ms?: number;
  stale: boolean;
  items?: { id: string; label: string; kind: 'tool' | 'skill'; state: 'missing' | 'available' | 'reported' | 'unknown' }[];
};
export type Profile = { capabilities?: CapabilityReport; program?: string; compute?: string; label: string; initials?: string; profile_revision?: string; role?: string; instructions?: string };
export const readProfile = (name: string, signal?: AbortSignal) => api<Profile>('/v1/agents/' + encodeURIComponent(name), { signal });

export function Brief({ role, instructions, change, busy }: {
  role: string; instructions: string; change: (fields: { role?: string; instructions?: string }) => void; busy: boolean;
}) {
  return <>
    <label>Responsibility<input value={role} placeholder="Features and fixes" readOnly={busy} onChange={event => change({ role: event.target.value })}/></label>
    <label>How to work <span className="muted">(optional)</span><textarea rows={4} value={instructions} readOnly={busy} onChange={event => change({ instructions: event.target.value })}/></label>
  </>;
}

const draftId = (name: string) => 'agent:' + name;
export const discardAgentDraft = (name: string) => saveSettingsDraft(draftId(name));

export function AgentName({ agent, agents, profile, csrf, changed, onClose }: {
  agent: AgentChoice; agents: AgentChoice[]; profile: Profile; csrf: string; changed: (saved: Profile) => void; onClose: () => void;
}) {
  const usual = agent.default_label || agent.program || agent.name;
  const id = draftId(agent.name);
  const [draft, setDraft] = useState(() => settingsDraft(id, {
    name: profile.label, initials: profile.initials ?? '', role: profile.role ?? '', instructions: profile.instructions ?? '', revision: profile.profile_revision ?? '',
  }));
  const { name, initials, role, instructions, revision } = draft;
  const [error, setError] = useState('');
  const [busy, setBusy] = useState(false);
  const [conflict, setConflict] = useState(false);
  const [latest, setLatest] = useState<Profile>();
  const field = useRef<HTMLInputElement>(null);
  useAnnounce(error, 'assertive');
  const label = name.trim() || usual;
  // The agent keeps its place in the list, so the preview shows the letters that every other screen will show.
  const mark = (own: string) => agentMarks(agents.map(item => item.name === agent.name ? { label, initials: own } : item)).get(label);
  function change(fields: Partial<typeof draft>) {
    const next = { ...draft, ...fields };
    setDraft(next);
    saveSettingsDraft(id, next);
    if (!conflict) setError('');
  }
  function denied(status?: number) {
    if (status !== 401 && status !== 403) return false;
    if (!field.current) return true;
    discardAgentDraft(agent.name);
    onClose();
    return true;
  }
  async function compare() {
    setBusy(true);
    try {
      const newer = await readProfile(agent.name);
      // A profile refresh may have closed the editor and discarded this draft.
      if (!field.current) return;
      if (!newer.profile_revision) throw new Error();
      setLatest(newer);
      change({ revision: newer.profile_revision });
      setConflict(false);
      setError('');
    } catch (cause) {
      const { status } = cause as ApiError;
      if (!denied(status)) setError(status === 404 ? 'This agent was removed.' : 'Could not load the newer version. Try again.');
    } finally { setBusy(false); }
  }
  async function save() {
    if (busy || conflict) return;
    setBusy(true);
    setError('');
    try {
      const body = { action: 'name', agent: agent.name, name: name.trim(), initials: initials.trim(),
        ...(revision && { role: role.trim(), instructions: instructions.trim(), profile_revision: revision }) };
      const saved = await api<Profile>('/v1/harness', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) }, csrf);
      if (!field.current) return;
      saveSettingsDraft(id);
      changed(saved);
      onClose();
    } catch (cause) {
      const failure = cause as ApiError;
      if (denied(failure.status)) return;
      if (revision && failure.status === 409 && failure.code !== 'name_taken') {
        setConflict(true);
        setLatest(undefined);
        setError('Someone else changed this agent. Review their version before saving.');
      } else setError(cause instanceof TypeError ? 'Could not reach Factory. Try again.' : failure.message);
      setBusy(false);
    }
  }
  function cancel() {
    if (!busy) { saveSettingsDraft(id); onClose(); }
  }
  return <Sheet open onClose={onClose} className="request-composer agent-name-form" labelledBy="agent-name-title" initialFocus={() => field.current}>
    <h2 id="agent-name-title">Edit agent</h2>
    <form noValidate autoComplete="off" onSubmit={event => { event.preventDefault(); void save(); }}>
      <div className="agent-name-fields">
        <Face name={label} initials={mark(initials.trim().toUpperCase())} agent captioned className="agent-mark"/>
        <label>Name<input ref={field} value={name} readOnly={busy} maxLength={40} placeholder={usual} aria-describedby={error ? 'agent-name-error' : undefined} onChange={event => change({ name: event.target.value })}/></label>
        <label>Initials<input value={initials} readOnly={busy} maxLength={2} placeholder={mark('')} onChange={event => change({ initials: event.target.value })}/></label>
      </div>
      {revision && <Brief {...draft} busy={busy} change={change}/>}
      {error && <p id="agent-name-error" className="error" data-message="error">{error}</p>}
      {conflict && <button type="button" className="secondary" disabled={busy} onClick={() => void compare()}>Review changes</button>}
      {latest && <section className="profile-comparison"><h3>Newer version</h3><strong>{latest.label} · {latest.initials || 'Automatic initials'}</strong>
        <p>{latest.role || 'No responsibility'}</p><p>{latest.instructions || 'No instructions'}</p></section>}
      <div className="confirm-layer-actions">
        <button type="button" className="secondary" disabled={busy} onClick={cancel}>Cancel</button>
        <button type="submit" disabled={busy || conflict}>Save</button>
      </div>
    </form>
  </Sheet>;
}

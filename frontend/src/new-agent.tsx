import { useState } from 'react';
import { Brief } from './agent-name';
import { useAnnounce } from './announcer';
import { api, type ApiError } from './api';
import { computeGuide, type Compute } from './compute';
import { ConnectedAgents } from './connected-agents';
import { saveSettingsDraft, settingsDraft } from './draft-storage';
import type { AgentView, Setup, Snapshot } from './harness-settings';
import { LoadingRows, QuietEmpty } from './page';
import { agentHref } from './route';
import { Select } from './select';

export const unavailable = (reason: string) => reason === 'update_worker' ? 'Update Factory there' : reason === 'needs_model' ? 'Choose a model' : 'Unavailable';

export function programName(setup: Setup, setups: Setup[]) {
  const same = setups.some(other => other.worker === setup.worker && other.program === setup.program && other.harness !== setup.harness);
  return same ? `${setup.program} · ${setup.harness}` : setup.program;
}

type Props = { snapshot?: Snapshot; compute?: Compute[]; csrf: string; refresh: () => Promise<void> };

export function NewAgent({ operator, ...props }: Props & { operator: boolean }) {
  const [personal, setPersonal] = useState(() => !operator || settingsDraft('kind', { own: false }).own);
  function choose(own: boolean) {
    setPersonal(own);
    saveSettingsDraft('kind', { own });
  }
  return <ConnectedAgents adding csrf={props.csrf}>{(own, form) => <>
    {operator && own && <div className="agent-kind" role="group" aria-label="Who runs it">
      <button type="button" aria-pressed={!personal} onClick={() => choose(false)}>Factory runs it</button>
      <button type="button" aria-pressed={personal} onClick={() => choose(true)}>I run it</button>
    </div>}
    {own && personal ? form : !operator ? <QuietEmpty>Personal connections unavailable</QuietEmpty> : !props.snapshot ? <LoadingRows/> : !props.snapshot.setups ? <QuietEmpty>Update Factory to add agents.</QuietEmpty> : <Managed {...props} setups={props.snapshot.setups}/>}
  </>}</ConnectedAgents>;
}

type Pair = Pick<Setup, 'worker' | 'harness' | 'program'>;

function choices(setups: Setup[], compute: Compute[] | undefined, draft: Pair) {
  const rows = setups.map(row => compute?.find(item => item.id === row.worker)?.paused ? { ...row, reason: 'paused' } : row);
  // Keep the pair stable when a refresh drops a setup, even if another offers the same harness.
  const selected = draft.worker ? rows.find(row => row.worker === draft.worker && row.harness === draft.harness) ?? {
    worker: draft.worker, harness: draft.harness, program: draft.program, reason: 'gone', adapter: '',
  } : rows.find(row => !row.reason) ?? rows[0];
  if (selected && !rows.includes(selected)) rows.push(selected);
  const label = (id: string) => compute?.find(item => item.id === id)?.name || id;
  const reason = (row: Setup) => row.reason === 'paused' ? 'Paused' : row.reason && unavailable(row.reason);
  return { rows, selected, label, reason };
}

function SetupFields({ rows, selected, label, reason, busy, choose }: ReturnType<typeof choices> & { busy: boolean; choose: (row: Setup) => void }) {
  const harnesses = [...new Set(rows.map(row => row.harness))];
  const options = rows.filter(row => row.harness === selected.harness);
  return <div className="agent-pair">
      <div><label htmlFor="new-harness">Agent harness</label>
        <Select id="new-harness" listboxLabel="Agent harness" disabled={busy} value={selected.harness} onChange={event => choose(rows.find(row => row.harness === event.target.value && row.worker === selected.worker && !row.reason) ?? rows.find(row => row.harness === event.target.value && !row.reason)!)}>
          {harnesses.map(id => {
            const first = rows.find(row => row.harness === id)!;
            const blocked = !rows.some(row => row.harness === id && !row.reason);
            return <option key={id} value={id} disabled={blocked}>{programName(first, rows)}{blocked && ` · ${reason(first)}`}</option>;
          })}
        </Select>
      </div>
      <div><label htmlFor="new-compute">Compute</label>
        <Select id="new-compute" listboxLabel="Compute" disabled={busy} value={selected.worker} onChange={event => choose(options.find(row => row.worker === event.target.value)!)}>
          {options.map(row => <option key={row.worker} value={row.worker} disabled={!!row.reason}>{label(row.worker)}{row.reason && ` · ${reason(row)}`}</option>)}
        </Select>
      </div>
    </div>;
}

export function MoveAgent({ agent, setups, compute, csrf, refresh }: Omit<Props, 'refresh'> & { agent: AgentView; setups: Setup[]; refresh: () => void }) {
  const [draft, setDraft] = useState<{ setup: Pair; revision: number }>();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  useAnnounce(error, 'assertive');
  const current = { worker: agent.worker!, harness: agent.harness!, program: agent.program || agent.harness! };
  const fields = choices(setups.map(row => row.move || row.reason ? row : { ...row, reason: 'update_worker' }), compute, draft?.setup ?? current);
  const { worker, harness, reason } = fields.selected;
  async function save() {
    if (!draft || busy || reason) return;
    setBusy(true);
    try {
      const body = { action: 'move', agent: agent.name, worker, harness, revision: draft.revision };
      await api('/v1/harness', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) }, csrf);
      setDraft(undefined);
      setError('');
    } catch (cause) {
      if ((cause as ApiError).code === 'conflict') setDraft(undefined);
      setError(cause instanceof TypeError ? 'Could not reach Factory. Try again.' : (cause as Error).message);
    } finally {
      setBusy(false);
      refresh();
    }
  }
  return <form className="new-agent-form" onSubmit={event => { event.preventDefault(); void save(); }}>
    <SetupFields {...fields} busy={busy} choose={setup => { setError(''); setDraft({ setup, revision: draft?.revision ?? agent.settings.revision }); }}/>
    {error && <p className="error" data-message="error">{error}</p>}
    {draft && <div className="confirm-layer-actions">
      <button type="button" className="secondary" disabled={busy} onClick={() => { setDraft(undefined); setError(''); }}>Cancel</button>
      <button disabled={busy || !!reason || (worker === current.worker && harness === current.harness)}>Save</button>
    </div>}
  </form>;
}

function Managed({ setups, snapshot, compute, csrf, refresh }: Props & { setups: Setup[] }) {
  const [draft, setDraft] = useState(() => settingsDraft('new', { name: '', role: '', instructions: '', worker: '', harness: '', program: '' }));
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  useAnnounce(error, 'assertive');
  const { name, role, instructions } = draft;
  const { rows, selected, label, reason } = choices(setups, compute, draft);
  if (!selected) return <QuietEmpty>No compute connected<a className="main setup-primary" href={computeGuide} target="_blank" rel="noopener noreferrer">Add compute</a></QuietEmpty>;
  function change(fields: Partial<typeof draft>, setup = selected) {
    const next = { ...draft, worker: setup.worker, harness: setup.harness, program: setup.program, ...fields };
    setDraft(next);
    saveSettingsDraft('new', next);
    setError('');
  }
  async function add() {
    if (selected.reason || !name.trim() || busy) return;
    setBusy(true);
    setError('');
    const hash = location.hash;
    try {
      const body = { action: 'create', worker: selected.worker, harness: selected.harness, name: name.trim(),
        ...(role.trim() && { role: role.trim() }), ...(instructions.trim() && { instructions: instructions.trim() }) };
      const agent = await api<{ name: string }>('/v1/harness', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) }, csrf);
      saveSettingsDraft('new');
      await refresh().catch(() => undefined);
      if (location.hash === hash) location.hash = agentHref(agent.name);
    } catch (cause) {
      const failure = cause as ApiError;
      setError(cause instanceof TypeError ? 'Could not reach Factory. Try again.' : failure.code === 'not_connected' ? 'Choose a connected compute.' :
        failure.code === 'needs_model' || failure.code === 'update_worker' ? unavailable(failure.code) : failure.message);
      setBusy(false);
    }
  }
  return <form className="new-agent-form" autoComplete="off" onSubmit={event => { event.preventDefault(); void add(); }}>
    <label>Name<input required value={name} placeholder="Builder" readOnly={busy} maxLength={40} aria-invalid={!!error} aria-describedby={error ? 'create-error' : undefined} onChange={event => change({ name: event.target.value })}/></label>
    <Brief role={role} instructions={instructions} change={change} busy={busy}/>
    <SetupFields rows={rows} selected={selected} busy={busy} label={label} reason={reason} choose={row => change({}, row)}/>
    {rows.filter(row => row.reason).map(row => <div key={JSON.stringify([row.worker, row.harness])} className="program-option">
      <span>{programName(row, rows)} · {label(row.worker)}</span>
      {row.reason === 'needs_model' && snapshot?.agents?.some(agent => agent.name === row.harness && !agent.worker) ? <a href={agentHref(row.harness) + '/model'}>Choose a model</a> : <span className="agent-state" data-tone="waiting">{reason(row)}</span>}
    </div>)}
    {error && <p id="create-error" className="error" data-message="error">{error}</p>}
    <div className="confirm-layer-actions"><button type="button" className="secondary" disabled={busy} onClick={() => { saveSettingsDraft('new'); location.hash = '#users'; }}>Cancel</button>
      <button disabled={busy || !!selected.reason || !name.trim()}>Add agent</button></div>
  </form>;
}

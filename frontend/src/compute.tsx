import { useEffect, useState } from 'react';
import { api, type ApiError } from './api';
import { announce, useAnnounce } from './announcer';
import { useClockWords } from './card-clock';
import { saveSettingsDraft, settingsDraft } from './draft-storage';
import { Face } from './face';
import { Icon, IconButton, IconLink } from './icons';
import { checkReason } from './model-step';
import { ListError, LoadingRows, Page, QuietEmpty } from './page';
import { agentHref, decodeRequestID } from './route';
import { updatedAgo } from './thread-card';

type Harness = { name: string; program?: string; ready: boolean; reason?: string };
export type Compute = {
  id: string; name?: string; online: boolean; paused: boolean; last_seen_at?: string;
  sandboxed: boolean; needs_update: boolean; running: number; harnesses: Harness[]; agents: { name: string; label: string }[];
};
export const computeGuide = 'https://github.com/leehosanganson/factory/blob/main/docs/features/rest-worker.md#standalone-http-worker';
export const computeLink = '#settings/compute';
export const computeHref = (id: string) => computeLink + '/' + encodeURIComponent(id);
const endpoint = '/v1/compute';

export function useCompute(enabled: boolean) {
  const [rows, setRows] = useState<Compute[]>();
  const [failed, setFailed] = useState(false);
  const [attempt, setAttempt] = useState(0);
  useEffect(() => {
    if (!enabled) return;
    const controller = new AbortController();
    let timer: number;
    async function load() {
      try {
        const data = await api<{ compute: Compute[] }>(endpoint, { signal: controller.signal });
        if (controller.signal.aborted) return;
        setRows(data.compute ?? []);
        setFailed(false);
      } catch (error) {
        if (controller.signal.aborted) return;
        setFailed(true);
        if ((error as ApiError).status === 404) return;
      }
      timer = window.setTimeout(load, 5000);
    }
    void load();
    return () => { controller.abort(); clearTimeout(timer); };
  }, [enabled, attempt]);
  return { rows, failed, refresh: () => setAttempt(value => value + 1), setRows };
}

function State({ item }: { item: Compute }) {
  const ago = useClockWords(() => item.last_seen_at ? 'Last seen ' + updatedAgo(new Date(item.last_seen_at)) : 'Offline');
  return <span className="compute-state">
    <span className="agent-state" data-tone={item.online ? 'ready' : 'waiting'} title={item.last_seen_at && new Date(item.last_seen_at).toLocaleString()}>{item.online ? 'Online' : ago}</span>
    {item.paused && <small>Paused</small>}{item.needs_update && <small>Needs update</small>}
  </span>;
}

function reason(code?: string) {
  switch (code) {
    case 'offline': return 'Offline';
    case 'checking': return 'Checking';
    case 'needs_model': return 'Choose a model';
    case 'update_worker': return 'Update Factory';
    case 'not_ready': return 'Not ready. Check the sandbox.';
    default: return checkReason(code);
  }
}

function Detail({ item, csrf, changed }: { item: Compute; csrf: string; changed: (row: Compute) => void }) {
  const draft = 'compute:' + item.id;
  const [edit, setEdit] = useState(() => settingsDraft(draft, { name: '', open: false }));
  const [forget, setForget] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  useAnnounce(error, 'assertive');
  const name = item.name || item.id;
  function rename(value?: string) {
    const next = { name: value ?? '', open: value !== undefined };
    saveSettingsDraft(draft, next.open ? next : undefined);
    setEdit(next);
    setError('');
  }
  async function change(fields?: { name?: string; paused?: boolean }) {
    if (busy) return;
    setBusy(true);
    setError('');
    try {
      const next = await api<Compute>(endpoint + '/' + encodeURIComponent(item.id), fields ? {
        method: 'PATCH', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(fields),
      } : { method: 'DELETE' }, csrf);
      if (!fields) {
        saveSettingsDraft(draft);
        if (location.hash === computeHref(item.id)) location.hash = computeLink;
        return;
      }
      if (fields.name !== undefined) rename();
      changed(next);
      announce(fields.paused === undefined ? 'Name saved' : fields.paused ? 'New work paused' : 'New work resumed');
    } catch (cause) {
      switch ((cause as ApiError).code) {
        case 'online': setError('Still online. Disconnect this compute first.'); break;
        case 'has_agents': setError('Remove its agents first.'); break;
        case 'name_taken': setError('That name is taken. Choose another.'); break;
        case 'invalid_request': setError('Use one line of up to 40 characters.'); break;
        case 'not_found': setError('This compute is gone. Return to Compute.'); break;
        default: setError('Could not save this change. Try again.');
      }
    } finally { setBusy(false); }
  }
  return <>
    <section>
      <div className="agent-head">
        <span className="compute-mark"><Icon name="monitor"/></span>
        <div><h2>{name}</h2>{item.name && <small className="muted">{item.id}</small>}</div>
        <State item={item}/>
        {!edit.open && <IconButton icon="edit" label="Rename compute" disabled={busy} onClick={() => rename(name)}/>}
      </div>
      {edit.open && <form className="compute-rename" onSubmit={event => { event.preventDefault(); void change({ name: edit.name.trim() }); }}>
        <label>Name<input autoFocus value={edit.name} placeholder={item.id} readOnly={busy} onChange={event => rename(event.target.value)}/></label>
        <button type="button" className="secondary" disabled={busy} onClick={() => rename()}>Cancel</button><button disabled={busy}>Save</button>
      </form>}
      {item.needs_update && <p data-message="note">Update Factory to use responsibilities and instructions.</p>}
      <ul className="agent-rows">
        <li className="agent-row"><strong>Sandbox</strong><span>{item.sandboxed ? 'On' : 'Off'}</span></li>
        <li className="agent-row"><strong>Active runs</strong><span>{item.running}</span></li>
        <li className="agent-row"><strong>New work</strong><button className="secondary" disabled={busy} onClick={() => void change({ paused: !item.paused })}>{item.paused ? 'Resume' : 'Pause'}</button></li>
      </ul>
    </section>
    {!!item.harnesses.length && <section><h3>Agent harnesses</h3><ul className="agent-rows">
      {item.harnesses.map(h => <li className="agent-row" key={h.name}><strong>{h.program || h.name}{h.program && item.harnesses.some(other => other !== h && other.program === h.program) && ` · ${h.name}`}</strong>
        <span className="agent-state" data-tone={h.ready ? 'ready' : 'waiting'}>{h.ready ? 'Ready' : reason(h.reason)}</span></li>)}
    </ul></section>}
    {!!item.agents.length && <section><h3>Agents</h3><ul className="agent-rows">
      {item.agents.map(agent => <li key={agent.name}><a className="agent-row" href={agentHref(agent.name)}><Face name={agent.label} agent captioned/><strong>{agent.label}</strong><Icon name="next"/></a></li>)}
    </ul></section>}
    {!item.online && (forget ? <div role="group" aria-label="Forget compute" className="compute-forget">
      <strong>Forget {name}?</strong><p>Its name and pause setting will be lost.</p>
      <button className="secondary" disabled={busy} onClick={() => { setForget(false); setError(''); }}>Cancel</button>{' '}
      <button className="danger" disabled={busy} onClick={() => void change()}>Forget</button>
    </div> : <div><button className="secondary agent-remove" disabled={busy} onClick={() => setForget(true)}>Forget compute</button></div>)}
    {error && <p className="error" data-message="error">{error}</p>}
  </>;
}

export function ComputePage({ hash, csrf }: { hash: string; csrf: string }) {
  const id = decodeRequestID(hash.slice(computeLink.length + 1));
  const { rows, failed, refresh, setRows } = useCompute(true);
  const item = rows?.find(row => row.id === id);
  const error = failed && 'Could not load compute. Check your connection.';
  useAnnounce(error, 'assertive');
  return <Page id="settings" className={'settings-page agents-page ' + (id ? 'agent-page' : '')} title={id ? 'Compute' : 'Compute settings'}
    back={<IconLink className="settings-back" icon="back" label={id ? 'Back to Compute' : 'Back to Settings'} href={id ? computeLink : '#settings'}/>}>
    {error && <ListError message={error} retry={refresh}/>}
    {!rows ? !failed && <LoadingRows/> : id ? item ? <Detail item={item} csrf={csrf} changed={next => {
      setRows(current => current?.map(row => row.id === id ? next : row));
      refresh();
    }}/> : <QuietEmpty>Compute not found</QuietEmpty> : <section>
      <div className="people-head agent-heading"><h2 id="compute-heading">Compute</h2><IconLink icon="plus" label="Add compute" href={computeGuide} target="_blank" rel="noopener noreferrer"/></div>
      <ul className="agent-rows" aria-labelledby="compute-heading">{rows.map(row => <li key={row.id}>
        <a className="agent-row" href={computeHref(row.id)}><Icon name="monitor"/><strong>{row.name || row.id}<small className="agent-role">{row.agents.map(agent => agent.label).join(', ')}</small></strong><State item={row}/><Icon name="next"/></a>
      </li>)}</ul>
      {!rows.length && <QuietEmpty>No compute connected</QuietEmpty>}
    </section>}
  </Page>;
}

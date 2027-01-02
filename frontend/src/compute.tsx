import { useEffect, useRef, useState } from 'react';
import { api, type ApiError } from './api';
import { announce, useAnnounce } from './announcer';
import { useClockWords } from './card-clock';
import { saveSettingsDraft, settingsDraft } from './draft-storage';
import { confirmedSetup, programLabel, setupNeed, type CheckSetup } from './check-setup';
import { Face } from './face';
import { Icon, IconButton, IconLink } from './icons';
import { joinedPath, useJoinComputer } from './join-computer';
import { checkReason } from './model-step';
import { ListError, LoadingRows, Page, QuietEmpty } from './page';
import { agentHref, decodeRequestID } from './route';
import { updatedAgo } from './dates';

type Harness = { name: string; program?: string; ready: boolean; reason?: string };
export type Compute = {
  id: string; name?: string; online: boolean; paused: boolean; last_seen_at?: string;
  project_checks?: CheckSetup[];
  sandboxed: boolean; needs_update: boolean; running: number; harnesses: Harness[]; agents: { name: string; label: string }[];
};
export const computeGuide = 'https://github.com/leehosanganson/factory/blob/main/docs/features/add-a-computer.md';
export const computeLink = '#settings/compute';
export const computeHref = (id: string) => computeLink + '/' + encodeURIComponent(id);
const endpoint = '/v1/compute';

export function useCompute(enabled: boolean) {
  const [rows, setRows] = useState<Compute[]>();
  const [failure, setFailure] = useState<'unsupported' | 'failed'>();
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
        setFailure(undefined);
      } catch (error) {
        if (controller.signal.aborted) return;
        const missing = (error as ApiError).status === 404;
        setFailure(missing ? 'unsupported' : 'failed');
        if (missing) { setRows(undefined); return; }
      }
      timer = window.setTimeout(load, 5000);
    }
    void load();
    return () => { controller.abort(); clearTimeout(timer); };
  }, [enabled, attempt]);
  return { rows, unsupported: failure === 'unsupported', failed: failure === 'failed', refresh: () => setAttempt(value => value + 1), setRows };
}

function ProjectChecks({ checks }: { checks?: CheckSetup[] }) {
  const problems = checks?.filter(confirmedSetup);
  if (!problems?.length) return null;
  return <section><h3>Project checks</h3><ul className="agent-rows">
    {problems.map(problem => <li className="agent-row" key={`${problem.environment}:${problem.program}`}>
      <strong>{programLabel(problem)} <small className="muted">{problem.environment === 'sandbox' ? 'Sandbox' : 'Host'}</small></strong>
      <span className="check-setup">{setupNeed(problem)}</span>
    </li>)}
  </ul></section>;
}

function State({ item }: { item: Compute }) {
  const ago = useClockWords(() => item.last_seen_at ? 'Last seen ' + updatedAgo(new Date(item.last_seen_at)) : 'Offline');
  const state = !item.online ? ago : item.paused ? 'Paused' : item.needs_update ? 'Update Factory' : 'Online';
  return <span className="compute-state agent-state" data-tone={state === 'Online' ? 'ready' : 'waiting'} title={item.last_seen_at && new Date(item.last_seen_at).toLocaleString()}>{state}</span>;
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

function HarnessRows({ item, joining = false }: { item: Compute; joining?: boolean }) {
  return <ul className="agent-rows">
    {item.harnesses.map(h => <li className="agent-row" key={h.name}><strong>{h.program || h.name}{h.program && item.harnesses.some(other => other !== h && other.program === h.program) && ` · ${h.name}`}</strong>
      <span className={joining ? undefined : 'agent-state'} data-tone={h.ready ? 'ready' : 'waiting'} data-result={h.ready ? 'available' : 'missing'}>
        {h.ready ? 'Ready' : joining && h.reason === 'credentials_unavailable' ? 'Needs a login' : reason(h.reason)}</span></li>)}
  </ul>;
}

function Detail({ item, csrf, changed, forgotten, joined, reported }: { joined?: boolean; reported: boolean; item: Compute; csrf: string; changed: (row: Compute) => void; forgotten: () => void }) {
  const draft = 'compute:' + item.id;
  const [edit, setEdit] = useState(() => settingsDraft(draft, { name: '', open: false }));
  const [forget, setForget] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  useAnnounce(error, 'assertive');
  const pencil = useRef<HTMLButtonElement>(null);
  const forgetButton = useRef<HTMLButtonElement>(null);
  const restoreFocus = useRef<'forget' | 'rename'>(undefined);
  useEffect(() => {
    if (!busy && restoreFocus.current) {
      (restoreFocus.current === 'forget' ? forgetButton : pencil).current?.focus();
      restoreFocus.current = undefined;
    }
  }, [busy, edit.open, forget]);
  const name = item.name || item.id;
  function rename(value?: string) {
    const next = { name: value ?? '', open: value !== undefined };
    saveSettingsDraft(draft, next.open ? next : undefined);
    if (!next.open) restoreFocus.current = 'rename';
    setEdit(next);
    setError('');
  }
  async function change(fields?: { name?: string; paused?: boolean }) {
    if (busy) return;
    setBusy(true);
    setError('');
    try {
      const path = !fields && joined ? joinedPath : endpoint;
      const next = await api<Compute>(path + '/' + encodeURIComponent(item.id), fields ? {
        method: 'PATCH', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(fields),
      } : { method: 'DELETE' }, csrf);
      if (!fields) {
        saveSettingsDraft(draft);
        forgotten();
        if (location.hash === computeHref(item.id)) location.hash = computeLink;
        return;
      }
      if (fields.name !== undefined) rename();
      changed(next);
      announce(fields.paused === undefined ? 'Name saved' : fields.paused ? 'New work paused' : 'New work resumed');
    } catch (cause) {
      const { status, code } = cause as ApiError;
      switch (status === 404 ? 'not_found' : code) {
        case 'too_many': setError('Too many named or paused machines. Forget an unused one first.'); break;
        case 'conflict': setError('This server cannot save compute changes. Contact the server admin.'); break;
        case 'online': setError('Still online. Disconnect this compute first.'); break;
        case 'has_agents': setError('Remove its agents first.'); break;
        case 'name_taken': setError('That name is taken. Choose another.'); break;
        case 'invalid_request': setError('Use one line of up to 40 characters.'); break;
        case 'not_found': setError('This compute is gone. Return to Compute.'); break;
        default: setError(cause instanceof TypeError ? 'Lost connection to Factory. Reconnect and check the change.' : 'Could not save this change.');
      }
    } finally { setBusy(false); }
  }
  return <>
    <section>
      <div className="agent-head">
        <span className="compute-mark"><Icon name="monitor"/></span>
        <div><h2>{name}</h2>{item.name && <small className="muted">{item.id}</small>}</div>
        <State item={item}/>
        {reported && !edit.open && <IconButton ref={pencil} icon="edit" label="Rename compute" disabled={busy} onClick={() => rename(name)}/>}
      </div>
      {edit.open && <form className="compute-rename" onSubmit={event => { event.preventDefault(); void change({ name: edit.name.trim() }); }}>
        <label>Name<input autoFocus value={edit.name} placeholder={item.id} readOnly={busy} onChange={event => rename(event.target.value)}/></label>
        <button type="button" className="secondary" disabled={busy} onClick={() => rename()}>Cancel</button><button disabled={busy}>Save</button>
      </form>}
      {reported && <ul className="agent-rows">
        <li className="agent-row"><strong>Sandbox</strong><span>{item.sandboxed ? 'On' : 'Off'}</span></li>
        <li className="agent-row"><strong>Active runs</strong><span>{item.running}</span></li>
        <li className="agent-row"><strong>New work</strong><button className="secondary" disabled={busy} onClick={() => void change({ paused: !item.paused })}>{item.paused ? 'Resume' : 'Pause'}</button></li>
      </ul>}
    </section>
    <ProjectChecks checks={item.project_checks} />
    {!!item.harnesses.length && <section><h3>Agent harnesses</h3><HarnessRows item={item}/></section>}
    {!!item.agents.length && <section><h3>Agents</h3><ul className="agent-rows">
      {item.agents.map(agent => <li key={agent.name}><a className="agent-row" href={agentHref(agent.name)}><Face name={agent.label} agent captioned className="agent-mark"/><strong>{agent.label}</strong><Icon name="next"/></a></li>)}
    </ul></section>}
    {joined !== undefined && (joined || !item.online) && (!joined && item.agents.length ? <p className="muted">Remove its agents before forgetting this compute.</p> : forget ? <div role="group" aria-label={joined ? 'Remove computer' : 'Forget compute'} className="compute-forget">
      <strong>{joined ? 'Remove' : 'Forget'} {name}?</strong><p>{joined ? 'Its key will stop working and active runs will stop. Its agents stay.' : 'Its name and pause setting will be lost.'}</p>
      <button autoFocus className="secondary" disabled={busy} onClick={() => { restoreFocus.current = 'forget'; setForget(false); setError(''); }}>Cancel</button>{' '}
      <button className="danger" disabled={busy} onClick={() => void change()}>{joined ? 'Remove' : 'Forget'}</button>
    </div> : <div><button ref={forgetButton} className="danger-text agent-remove" disabled={busy} onClick={() => setForget(true)}>{joined ? 'Remove computer' : 'Forget compute'}</button></div>)}
    {error && <p className="error" data-message="error">{error}</p>}
  </>;
}

export function ComputePage({ hash, csrf, onNewRequest }: { hash: string; csrf: string; onNewRequest: () => void }) {
  const join = useJoinComputer(csrf);
  const id = decodeRequestID(hash.slice(computeLink.length + 1));
  const { rows: reported, unsupported, failed, refresh, setRows } = useCompute(true);
  // A key survives a restart, even before the computer sends its first report.
  const missing = join.joined?.computers.filter(c => !reported?.some(row => row.id === c.id)) ?? [];
  const rows = reported?.concat(missing.map(c => ({ ...c, name: c.name === c.id ? undefined : c.name,
    paused: false, sandboxed: false, needs_update: false, running: 0, harnesses: [], agents: [] })));
  const arrived = rows?.find(row => row.id === join.connected);
  useAnnounce(!!arrived?.online && `${arrived.name || arrived.id} is connected`);
  const item = rows?.find(row => row.id === id);
  const error = failed && 'Could not load compute. Check your connection.';
  useAnnounce(error, 'assertive');
  return <Page id="settings" className={'settings-page agents-page ' + (id ? 'agent-page' : '')} title="Compute" tools={!id && rows && (join.tools || <IconLink icon="plus" label="Add compute" href={computeGuide} target="_blank" rel="noopener noreferrer"/>)}
    back={<IconLink className="settings-back" icon="back" label={id ? 'Back to Compute' : 'Back to Settings'} href={id ? computeLink : '#settings'}/>}>
    {error && <ListError message={error} retry={refresh}/>}
    {join.failure}
    {unsupported ? <QuietEmpty>This server does not support Compute.</QuietEmpty> : !rows ? !failed && <LoadingRows/> : id ? item ? <Detail item={item} csrf={csrf} joined={join.joined?.computers.some(c => c.id === id)} reported={!!reported?.some(c => c.id === id)} changed={next => {
      setRows(current => current?.map(row => row.id === id ? next : row));
      refresh();
    }} forgotten={() => { setRows(current => current?.filter(row => row.id !== id)); refresh(); }}/> : join.joined && <QuietEmpty>Compute not found</QuietEmpty> : <section>
      {join.sheet(computeGuide, id => {
        const name = arrived?.name || id;
        return arrived?.online ? <>
          <p><strong>{name}</strong> is connected.</p>
          {arrived.harnesses.length ? <HarnessRows item={arrived} joining/> : <p>Install Claude Code, Codex, OpenCode or Pi on it.</p>}
          <div className="join-actions"><button className="secondary" onClick={join.close}>Done</button><button onClick={() => { join.close(); onNewRequest(); }}>New ticket</button></div>
        </> : <>
          <p><strong>{name}</strong> joined. Now start it there, with the line that the command printed.</p>
          <div className="join-wait"><span>Waiting for {name} to start…</span></div>
        </>;
      })}
      <ul className="agent-rows compute-list" aria-label="Compute">{rows.map(row => <li key={row.id}>
        <a className="agent-row compute-row" href={computeHref(row.id)}><Icon name="monitor"/><strong>{row.name || row.id}<small className="agent-role">{row.agents.map(agent => agent.label).join(', ')}</small></strong><State item={row}/><Icon name="next"/></a>
      </li>)}</ul>
      {!rows.length && <QuietEmpty>No compute connected</QuietEmpty>}
    </section>}
  </Page>;
}

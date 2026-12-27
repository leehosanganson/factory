import { useEffect, useRef, useState } from 'react';
import { announce, useAnnounce } from './announcer';
import { saveSettingsDraft, settingsDraft } from './draft-storage';
import { checkFailure, savedDate, sendSettings, serviceLabel, watchCheck, type AgentView, type Snapshot } from './harness-settings';
import { confirmLayer } from './layer';
import { availableSetups } from './model-step';

type Pair = { provider: string; model: string };
const same = (a: Pair, b: Pair) => a.provider === b.provider && a.model === b.model;
const defaults = { provider: '', model: '' };
const ownService = (agent: AgentView) => agent.adapter === 'claude' ? 'anthropic' : agent.adapter === 'codex' ? 'openai' : '';

export function ModelPicker({ agent, snapshot, csrf, refresh }: { agent: AgentView; snapshot: Snapshot; csrf: string; refresh: () => void }) {
  const setups = availableSetups(snapshot, agent);
  const allowDefault = !!agent.worker || (setups.length > 0 && setups.every(item => !item.reason));
  const models = agent.worker ? [] : agent.worker_models ?? [];
  const draft = 'model:' + agent.name;
  const [manual, setManual] = useState(() => settingsDraft(draft, { provider: agent.settings.provider, model: agent.settings.model, open: false }));
  const [query, setQuery] = useState('');
  const [choice, setChoice] = useState<Pair>();
  const [result, setResult] = useState<AgentView['settings']>();
  const [key, setKey] = useState('');
  const [replace, setReplace] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const active = useRef<AbortController | null>(null);
  const writes = useRef(Promise.resolve());
  const current = useRef(agent.settings);
  useEffect(() => () => active.current?.abort(), []);
  useEffect(() => {
    const next = agent.settings;
    if (!busy && next.revision >= current.current.revision && (next.revision > current.current.revision || next.validation >= current.current.validation)) {
      current.current = next;
    }
  }, [agent.settings, busy]);
  const settings = result && (result.revision > agent.settings.revision || result.revision === agent.settings.revision && result.validation > agent.settings.validation) ? result : agent.settings;
  const selected = choice ?? settings;
  const provider = selected.provider || ownService(agent);
  const offered = !!provider && agent.api_key_providers?.includes(provider);
  const shared = snapshot.agents?.filter(other => other.name !== agent.name && other.api_key_providers?.includes(provider)).map(other => other.label) ?? [];
  const saved = snapshot.saved_keys?.find(item => item.provider === provider);
  const failed = !busy && same(settings, selected) && settings.status === 'failed';
  const needsKey = failed && ['authentication_rejected', 'credentials_unavailable'].includes(settings.failure_reason ?? '');
  const failure = failed && checkFailure({ ...settings, provider, model: selected.model || 'the harness default' }, !!offered);
  const online = snapshot.worker_online && setups.length > 0;
  const state = busy ? 'Testing' : !online ? 'Offline' : !same(selected, settings) ? 'Not saved' : failed ? 'Failed' : settings.status === 'pending' ? 'Testing' : settings.confirmed ? 'In use' : settings.status === 'passed' ? 'Passed' : 'Not tested';
  useAnnounce(error || failure, 'assertive');

  function choose(pair: Pair, credential?: 'replace' | 'remove') {
    active.current?.abort();
    const controller = new AbortController();
    active.current = controller;
    const { signal } = controller;
    setChoice(pair);
    setBusy(true);
    setError('');
    if (!credential) { setKey(''); setReplace(false); }
    // Writes share a revision. Finish an in-flight POST before using its revision, but cancel the old observation immediately.
    writes.current = writes.current.then(async () => {
      if (signal.aborted) return;
      async function send(action: string, extra?: object) {
        const { revision, validation } = current.current;
        current.current = await sendSettings(csrf, agent.name, { action, revision, validation, ...extra });
        if (!signal.aborted) setResult(current.current);
      }
      const { provider, model } = pair;
      if (!current.current.revision || !same(current.current, pair) || credential) {
        await send('save', { provider, model, ...(credential === 'replace' && { api_key: key }), ...(credential === 'remove' && { remove_key: true }) });
        if (signal.aborted) return;
        setKey('');
        setReplace(false);
        saveSettingsDraft(draft);
      }
      await send('validate', { use: true });
      if (signal.aborted) return;
      const test = current.current;
      if (test.status === 'pending') await watchCheck(agent.name, test.validation, signal, view => {
        if (!signal.aborted && view.settings.revision === test.revision && view.settings.validation === test.validation) current.current = view.settings;
      });
      if (signal.aborted) return;
      if (current.current.status === 'passed' && !current.current.confirmed) await send('confirm');
      if (signal.aborted) return;
      setResult(current.current);
      setChoice(undefined);
      if (current.current.confirmed) announce((model || 'Harness default') + ' in use');
    }).catch(cause => {
      if (!signal.aborted) setError(cause instanceof TypeError ? 'Could not reach Factory. Try again.' : cause.message);
    }).finally(() => {
      if (!signal.aborted) { setBusy(false); refresh(); }
    });
  }
  function edit(fields: Partial<Pair>) {
    const next = { ...manual, ...fields, open: true };
    setManual(next);
    saveSettingsDraft(draft, next);
  }
  const warning = saved && shared.length ? 'Removing or replacing this key also affects ' + shared.join(', ') + '.' : '';
  async function removeKey() {
    if (await confirmLayer({ title: 'Remove saved key?', body: warning || 'This cannot be undone.', action: 'Remove', danger: true })) choose(selected, 'remove');
  }
  const showKey = offered && (saved ? replace : needsKey);
  const info = (error || failure || (offered && saved) || showKey) && <div className="model-key">
    {(error || failure) && <p className="error" data-message="error">{error || failure}</p>}
    {offered && saved && !replace && <div className="saved-key">
      <span className="muted">Key saved {savedDate(new Date(saved.saved_at))}</span>
      <button type="button" className="secondary" disabled={busy} onClick={() => setReplace(true)}>Replace key</button>
      <button type="button" className="secondary" disabled={busy} onClick={() => void removeKey()}>Remove saved key</button>
    </div>}
    {showKey && <>
      {warning && <p className="muted">{warning}</p>}
      <form onSubmit={event => { event.preventDefault(); choose(selected, 'replace'); }}>
        <label>API key for {serviceLabel(provider)}<input type="password" autoFocus={replace} autoComplete="off" value={key} readOnly={busy} onChange={event => setKey(event.target.value)}/></label>
        {replace && <button type="button" className="secondary" disabled={busy} onClick={() => { setKey(''); setReplace(false); }}>Cancel</button>}
        <button disabled={!key || busy}>Save and test</button>
      </form>
    </>}
  </div>;
  function row(pair: Pair) {
    const picked = same(pair, selected);
    return <li key={pair.model}>
      <button type="button" className="model-choice" aria-pressed={picked} disabled={!online} onClick={() => choose(pair)}>
        <span>{pair.model || 'Harness default'}</span>
        {picked && <small className="model-state" data-state={state}>{state}</small>}
      </button>
      {picked && info}
    </li>;
  }
  const services = [...new Set(models.map(item => item.provider))].sort();
  const matches = models.filter(pair => `${serviceLabel(pair.provider)} ${pair.model}`.toLowerCase().includes(query.trim().toLowerCase()));
  const custom = !agent.worker && (!models.length || manual.open || !!selected.model && !models.some(pair => same(pair, selected)));
  return <div className="model-picker">
    {!online && <p className="muted">Connect the compute to test models.</p>}
    {!!models.length && <input type="search" aria-label="Search models or services" placeholder="Search models or services" value={query} onChange={event => setQuery(event.target.value)}/>}
    {allowDefault && <ul className="agent-rows">{row(defaults)}</ul>}
    {services.map(service => {
      const group = matches.filter(pair => pair.provider === service);
      return group.length > 0 && <section key={service}><h3>{serviceLabel(service)}</h3><ul className="agent-rows">{group.map(row)}</ul></section>;
    })}
    {!!query && !matches.length && <p className="muted">No matching models</p>}
    {custom ? <>
      {selected.model && !models.some(pair => same(pair, selected)) && <ul className="agent-rows">{row(selected)}</ul>}
      <form className="new-agent-form" onSubmit={event => { event.preventDefault(); choose({ provider: manual.provider.trim(), model: manual.model.trim() }); }}>
        <label>AI service<input value={manual.provider} maxLength={128} onChange={event => edit({ provider: event.target.value })}/></label>
        <label>Model name<input value={manual.model} maxLength={128} onChange={event => edit({ model: event.target.value })}/></label>
        <button disabled={!online || !manual.provider.trim() || !manual.model.trim()}>Save and test</button>
      </form>
    </> : !agent.worker && <button type="button" className="secondary" onClick={() => edit({})}>Type a model</button>}
  </div>;
}

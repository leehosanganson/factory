import { useEffect, useRef, useState } from 'react';
import { announce, useAnnounce } from './announcer';
import { saveSettingsDraft, settingsDraft } from './draft-storage';
import { checkFailure, savedDate, sendSettings, serviceLabel, watchCheck, type AgentView, type Snapshot } from './harness-settings';
import { Icon } from './icons';
import { confirmLayer } from './layer';
import { availableSetups } from './model-step';

type Pair = { provider: string; model: string };
const same = (a: Pair, b: Pair) => a.provider === b.provider && a.model === b.model;
const defaults = { provider: '', model: '' };
const ownService = (agent: AgentView) => agent.adapter === 'claude' ? 'anthropic' : agent.adapter === 'codex' ? 'openai' : '';

// Rank small typing errors only. Model IDs are bounded to 128 characters.
function nearby(models: Pair[], typed: string) {
  const word = typed.trim().toLowerCase();
  if (word.length < 2 || word.length > 128) return [];
  const limit = word.length < 4 ? 1 : 2;
  function distance(name: string) {
    let row = Array.from({ length: word.length + 1 }, (_, i) => i);
    for (const letter of name.toLowerCase()) {
      const next = [row[0] + 1];
      for (let i = 0; i < word.length; i++) {
        next.push(Math.min(next[i] + 1, row[i + 1] + 1, row[i] + Number(letter !== word[i])));
      }
      row = next;
    }
    return row[word.length];
  }
  return models.filter(pair => Math.abs(pair.model.length - word.length) <= limit)
    .map(pair => ({ pair, edits: distance(pair.model) })).filter(item => item.edits <= limit)
    .sort((a, b) => a.edits - b.edits).slice(0, 3).map(item => item.pair);
}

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
  const [editing, setEditing] = useState<Pair>();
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
  const inUse = settings.in_use;
  const provider = selected.provider || ownService(agent);
  const offered = !!provider && agent.api_key_providers?.includes(provider);
  const failed = !busy && same(settings, selected) && settings.status === 'failed';
  const needsKey = failed && ['authentication_rejected', 'credentials_unavailable'].includes(settings.failure_reason ?? '');
  const failure = failed && checkFailure({ ...settings, provider, model: selected.model || 'the harness default' }, !!offered, !!editing);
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
    if (!credential) { setKey(''); setEditing(undefined); }
    // Writes share a revision. Finish an in-flight POST before using its revision, but cancel the old observation immediately.
    writes.current = writes.current.then(async () => {
      if (signal.aborted) return;
      async function send(action: string, extra?: object) {
        const { revision, validation } = current.current;
        current.current = await sendSettings(csrf, agent.name, { action, revision, validation, ...extra });
        if (!signal.aborted) setResult(current.current);
      }
      const { provider, model } = pair;
      const save = !current.current.revision || !same(current.current, pair) || !!credential;
      if (save) {
        await send('save', { provider, model, ...(credential === 'replace' && { api_key: key }), ...(credential === 'remove' && { remove_key: true }) });
        if (signal.aborted) return;
        setKey('');
        setEditing(undefined);
        saveSettingsDraft(draft);
      }
      if (!save || !current.current.confirmed) await send('validate', { use: true });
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
  function details(pair: Pair, picked: boolean) {
    const provider = pair.provider || ownService(agent);
    const offered = !!provider && agent.api_key_providers?.includes(provider);
    const shared = snapshot.agents?.filter(other => other.name !== agent.name && other.api_key_providers?.includes(provider)).map(other => other.label) ?? [];
    const saved = snapshot.saved_keys?.find(item => item.provider === provider);
    const warning = saved && shared.length ? 'Removing or replacing this key also affects ' + shared.join(', ') + '.' : '';
    async function removeKey() {
      if (await confirmLayer({ title: 'Remove saved key?', body: warning || 'This cannot be undone.', action: 'Remove', danger: true })) choose(pair, 'remove');
    }
    const replace = !!editing && same(editing, pair);
    const showKey = offered && (saved ? replace : picked && needsKey && !editing);
    const message = picked && (error || failure);
    const manage = offered && saved && !editing && (!picked || !failed || needsKey);
    return (message || manage || showKey) && <div className="model-key">
      {message && <p className="error" data-message="error">{message}</p>}
      {manage && <div className="saved-key">
        <span className="muted">Key saved {savedDate(new Date(saved.saved_at))}</span>
        <button type="button" className="secondary" disabled={busy} onClick={() => { setKey(''); setEditing(pair); }}>Replace key</button>
        <button type="button" className="danger-text" disabled={busy} onClick={() => void removeKey()}>Remove saved key</button>
      </div>}
      {showKey && <>
        {warning && <p className="muted">{warning}</p>}
        <form onSubmit={event => { event.preventDefault(); choose(pair, 'replace'); }}>
          <label>API key for {serviceLabel(provider)}<input type="password" autoFocus={replace} autoComplete="off" value={key} readOnly={busy} onChange={event => setKey(event.target.value)}/></label>
          {replace && <button type="button" className="secondary" disabled={busy} onClick={() => { setKey(''); setEditing(undefined); }}>Cancel</button>}
          <button disabled={!key || busy}>Save and test</button>
        </form>
      </>}
    </div>;
  }
  function row(pair: Pair) {
    const picked = same(pair, selected);
    const label = picked ? state : inUse && same(inUse, pair) ? 'In use' : undefined;
    return <li key={pair.model}>
      <button type="button" className="model-choice" aria-pressed={picked} disabled={!online} onClick={() => choose(pair)}>
        <Icon name="check"/><span>{pair.model || 'Harness default'}</span>
        {label && <small className="model-state" data-state={label}>{label}</small>}
      </button>
      {label && details(pair, picked)}
    </li>;
  }
  const listed = inUse?.model && !models.some(pair => same(pair, inUse)) ? [...models, inUse] : models;
  const services = [...new Set(listed.map(item => item.provider))].sort();
  const matches = listed.filter(pair => `${serviceLabel(pair.provider)} ${pair.model}`.toLowerCase().includes(query.trim().toLowerCase()));
  const suggestions = matches.length ? [] : nearby(models, query);
  const custom = !agent.worker && (!models.length || manual.open || !!selected.model && !models.some(pair => same(pair, selected)));
  const typed = { provider: manual.provider.trim(), model: manual.model.trim() };
  const corrections = custom && !models.some(pair => same(pair, typed)) ? nearby(models.filter(pair => pair.provider === typed.provider), typed.model) : [];
  return <div className="model-picker">
    {!online && <p className="muted">Connect the compute to test models.</p>}
    {!!models.length && <div className="model-search"><Icon name="search"/><input type="search" aria-label="Search models or services" placeholder="Search models or services" value={query} onChange={event => setQuery(event.target.value)}/></div>}
    {(allowDefault || inUse?.model === '') && <ul className="agent-rows">{row(defaults)}</ul>}
    {!!suggestions.length && <h3>Similar models</h3>}
    {services.map(service => {
      const group = (matches.length ? matches : suggestions).filter(pair => pair.provider === service);
      return group.length > 0 && <section key={service}><h3>{serviceLabel(service)}</h3><ul className="agent-rows">{group.map(row)}</ul></section>;
    })}
    {!!query && !matches.length && !suggestions.length && <p className="muted">No matching models</p>}
    {custom ? <>
      {selected.model && !listed.some(pair => same(pair, selected)) && <ul className="agent-rows">{row(selected)}</ul>}
      <form className="new-agent-form" onSubmit={event => { event.preventDefault(); choose(typed); }}>
        <label>AI service<input value={manual.provider} maxLength={128} onChange={event => edit({ provider: event.target.value })}/></label>
        <label>Model name<input value={manual.model} maxLength={128} onChange={event => edit({ model: event.target.value })}/></label>
        {!!corrections.length && <div role="group" aria-label="Similar models">
          {corrections.map(pair => <button key={pair.model} type="button" className="secondary" disabled={!online || busy} onClick={() => {
            setManual({ ...pair, open: false });
            setQuery('');
            choose(pair);
          }}>{pair.model}</button>)}
        </div>}
        <button disabled={!online || !typed.provider || !typed.model}>Save and test</button>
      </form>
    </> : !agent.worker && <button type="button" className="secondary" onClick={() => edit({})}>Type a model</button>}
  </div>;
}

import { Select } from './select';
import { Hint } from './hint';
import { Icon } from './icons';
import { ListError } from './page';
import { longAge } from './dates';
import { useEffect, useRef, useState, type Dispatch, type SetStateAction } from 'react';
import { announce, useAnnounce } from './announcer';

type Settings = { revision: number; validation: number; provider: string; model: string; status: string; confirmed: boolean; in_use?: WorkerModel; checked_at?: string; failure_reason?: string };
type WorkerModel = { provider: string; model: string };
type SavedKey = { provider: string; saved_at: string };
export type Setup = { move?: boolean; worker: string; harness: string; adapter: string; program: string; reason?: string };
export type AgentView = { role?: string; profile_revision?: string; name: string; label: string; initials?: string; program?: string; worker?: string; harness?: string; adapter: string; ready: boolean; settings: Settings; worker_models?: WorkerModel[]; api_key_providers?: string[]; signed_in?: boolean };
export type Snapshot = { move_agents?: boolean; setups?: Setup[]; settings: Settings; worker_online: boolean; execution_ready: boolean; worker_models: WorkerModel[]; saved_keys?: SavedKey[]; api_key_providers?: string[]; signed_in?: boolean; agents?: AgentView[] };

const loadFailure = 'Factory could not load agents. Check your connection.';

// savedDate names a day, with its year only when that is not this year.
export const savedDate = (day: Date) => day.toLocaleDateString(undefined, { month: 'short', day: 'numeric', year: day.getFullYear() === new Date().getFullYear() ? undefined : 'numeric' });

// withLinks turns web addresses in plain text, such as platform.openai.com, into links.
function withLinks(text: string) {
  return text.split(/((?:https?:\/\/)?(?:[a-z0-9-]+\.)+(?:com|org|io|net|dev)(?:\/[^\s.,;)]*)?)/i).map((part, index) => {
    if (index % 2 === 0) return part;
    const href = /^https?:\/\//i.test(part) ? part : `https://${part}`;
    return <a key={index} href={href} target="_blank" rel="noopener noreferrer">{part}</a>;
  });
}

// What happened, then what to do. keyBox says whether this page has an API key box for the service.
const failureMessages: Record<string, (service: string, model: string, keyBox: boolean, editingKey: boolean) => string> = {
  credentials_unavailable: (service, _model, keyBox) => keyBox ? `Add an API key for ${service}.` : 'Sign in on the compute and try again.',
  authentication_rejected: (service) => `${service} rejected the login or key. Replace the key or sign in again.`,
  model_unavailable: (service, model, _keyBox, editingKey) => `${service} does not offer ${model}.` + (editingKey ? '' : ' Pick another model.'),
  provider_unreachable: () => 'Check the network connection and service address.',
  quota_exhausted: () => "The AI service's limit is reached. Try again later or choose another agent.",
  timeout: () => 'The test timed out. Try again.',
  unknown_provider: () => 'Unknown AI service. Choose another or check the name.',
};
const unknownFailure = 'Test failed. Check the harness logs and try again.';

// Refusals that no change on this page can fix; the server's own words say why.
const serverWords = ['Update Factory on that computer first.', 'This program needs a model there, so it cannot run on its own settings yet.'];

// Turns a failed API response into a sentence that says what to do next.
function explainFailure(status: number, code: string | undefined, message: string | undefined): string {
  if (status === 409 && code === 'not_ready') return "Test this model first. It can be used only after a passing test, with the compute connected.";
  if (message === 'Unknown agent.') return 'This agent was removed.';
  if (message && serverWords.includes(message)) return message;
  if (status === 409) return 'These settings changed in another window. Reload this page, then try again.';
  if (status === 400 && message?.includes('API key')) return message;
  if (status === 400) return 'Names must start with a letter or digit and use only letters, digits, dots, underscores, slashes, and dashes. Pick a name from the list if you are unsure.';
  if (status === 503 && message?.includes('API key')) return message;
  if (status === 503) return 'Factory could not save your settings. Wait a moment, then try again.';
  return message || 'Something went wrong. Try again.';
}

// The snapshot as one agent sees it. Without named agents, the snapshot already is the single agent.
export function scopeView(snapshot: Snapshot, agentName: string | undefined): Snapshot {
  const agent = snapshot.agents?.find((item) => item.name === agentName);
  if (!agent) return snapshot;
  return { ...snapshot, settings: agent.settings, worker_models: agent.worker_models ?? [], api_key_providers: agent.api_key_providers ?? [], execution_ready: agent.ready, signed_in: agent.signed_in };
}

// Writes one agent's part of a scoped view back into the full snapshot, leaving the other agents as they were.
function mergeView(snapshot: Snapshot, agentName: string | undefined, view: Snapshot): Snapshot {
  if (!snapshot.agents?.some((item) => item.name === agentName)) return view;
  return { ...snapshot, saved_keys: view.saved_keys, agents: snapshot.agents.map((item) => item.name === agentName ? { ...item, settings: view.settings, worker_models: view.worker_models, api_key_providers: view.api_key_providers, ready: view.execution_ready } : item) };
}

// checkFailure says why the last test failed, and what to do next.
export const checkFailure = (settings: Settings, keyBox: boolean, editingKey = false) =>
  failureMessages[settings.failure_reason ?? '']?.(serviceLabel(settings.provider), settings.model, keyBox, editingKey) ?? unknownFailure;

export async function readSettings(signal: AbortSignal): Promise<Snapshot> {
  const response = await fetch('/ui/api/v1/harness', { signal, cache: 'no-store', credentials: 'same-origin' });
  if (!response.ok) throw new Error(loadFailure);
  return await response.json();
}

// sendSettings changes the settings of one agent, or of the only one.
export async function sendSettings(csrf: string, agentName: string | undefined, body: Record<string, unknown>): Promise<Settings> {
  const response = await fetch('/ui/api/v1/harness', { method: 'POST', credentials: 'same-origin', headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': csrf }, body: JSON.stringify({ ...(agentName ? { agent: agentName } : {}), ...body }) });
  const value = await response.json().catch(() => ({}));
  if (!response.ok) throw new Error(explainFailure(response.status, value.error?.code, value.error?.message));
  return value as Settings;
}

// Resolves after ms, or rejects at once if the page unmounts first.
const pause = (ms: number, signal: AbortSignal) => new Promise<void>((resolve, reject) => {
  if (signal.aborted) { reject(new DOMException('Aborted', 'AbortError')); return; }
  const timer = window.setTimeout(() => { signal.removeEventListener('abort', onAbort); resolve(); }, ms);
  const onAbort = () => { window.clearTimeout(timer); reject(new DOMException('Aborted', 'AbortError')); };
  signal.addEventListener('abort', onAbort, { once: true });
});

// A check can fail for a moment, so it is retried before the result is called unknown.
async function fetchCheck(signal: AbortSignal): Promise<Snapshot> {
  for (let attempt = 1; ; attempt++) {
    try { return await readSettings(signal); } catch (cause) {
      if (signal.aborted) throw cause;
      if (attempt === 3) throw new Error('Could not check the test result. The test may still be running; its result will appear after you refresh the page.', { cause });
      await pause(attempt * 1000, signal);
    }
  }
}

// The Worker answers a test later, so watch for its result. seen gets every view of the agent read on the way.
export async function watchCheck(agentName: string | undefined, validation: number, signal: AbortSignal, seen: (view: Snapshot) => void): Promise<void> {
  for (let attempt = 0; attempt < 120; attempt++) {
    await pause(1000, signal);
    const scoped = scopeView(await fetchCheck(signal), agentName);
    if (signal.aborted) return;
    seen(scoped);
    if (scoped.settings.validation !== validation) throw new Error('A newer test started, perhaps from another window. Its result appears below.');
    if (scoped.settings.status !== 'pending') return;
  }
  throw new Error('The test is still running. This page updates when it finishes.');
}

// useHarness reads what the Worker's agents run on, and keeps it current while the page is open.
export function useHarness(csrf: string, onReady?: () => void, enabled = true) {
  const [snapshot, setSnapshot] = useState<Snapshot>();
  const [attempt, setAttempt] = useState(0);
  const [failed, setFailed] = useState(false);
  // onReady tells the page that the helper can now take requests, so it can re-read readiness.
  const ready = snapshot?.execution_ready === true;
  useEffect(() => { if (ready) onReady?.(); }, [ready, onReady]);
  useEffect(() => {
    if (!enabled) return;
    const controller = new AbortController();
    const refresh = async () => {
      try {
        const value = await readSettings(controller.signal);
        if (!controller.signal.aborted) { setSnapshot(value); setFailed(false); }
      } catch {
        // A failed refresh keeps the last known status and says so, instead of showing it as current.
        if (!controller.signal.aborted) setFailed(true);
      }
    };
    void refresh();
    const timer = window.setInterval(() => void refresh(), 3000);
    return () => { controller.abort(); window.clearInterval(timer); };
  }, [csrf, attempt, enabled]);
  useAnnounce(enabled && !snapshot && !failed && 'Loading settings', 'polite', 1000);
  useAnnounce(failed && !snapshot && loadFailure, 'assertive');
  return {
    snapshot, setSnapshot, refresh: () => setAttempt(value => value + 1),
    problem: failed && !snapshot && <ListError message={loadFailure} retry={() => setAttempt(value => value + 1)}/>,
    stale: failed && snapshot && <p className="muted">Can't reach Factory right now; showing the last known status.</p>,
  };
}

// Older servers have no setups and still require this form inside a draft.
export function HarnessSettings({ csrf, snapshot, setSnapshot }: Omit<AgentProps, 'agentName'>) {
  const [chosen, setChosen] = useState('');
  const agents = snapshot?.agents ?? [];
  const agentName = agents.length > 0 ? (agents.find((item) => item.name === chosen) ?? agents[0]).name : undefined;
  return <section className="harness-embedded" aria-labelledby="harness-title">
    <h3 id="harness-title">AI model</h3>
    {agents.length > 1 && <div className="harness-form">
      <div className="label-hint"><label htmlFor="harness-agent">Agent</label><Hint id="agent-hint" label="About agents">Each agent has its own settings.</Hint></div>
      <Select listboxLabel="Agent" id="harness-agent" aria-describedby="agent-hint" value={agentName} onChange={(event) => setChosen(event.target.value)}>
        {agents.map((item) => <option key={item.name} value={item.name}>{item.label}</option>)}
      </Select>
    </div>}
    {snapshot && <AgentHarnessSettings key={agentName ?? ''} csrf={csrf} snapshot={snapshot} agentName={agentName} setSnapshot={setSnapshot} named={agents.length > 1} />}
  </section>;
}

type AgentProps = { csrf: string; snapshot: Snapshot; agentName: string | undefined; setSnapshot: Dispatch<SetStateAction<Snapshot | undefined>>; named?: boolean };

// Services the helper's agents use, named from their provider constants (Claude Code, Codex, OpenCode and Gemini CLI). Shown only when the helper has not reported its own list yet.
const knownServices = ['anthropic', 'openai', 'google'];
const serviceNames: Record<string, string> = { anthropic: 'Anthropic', openai: 'OpenAI', google: 'Google' };
export const serviceLabel = (name: string) => serviceNames[name] ?? name;
// typoDistance counts the single-letter edits (including swapping two neighbours) between two names, ignoring case.
function typoDistance(a: string, b: string) {
  const x = a.toLowerCase(), y = b.toLowerCase();
  const d = Array.from({ length: x.length + 1 }, (_, i) => Array.from({ length: y.length + 1 }, (_, j) => (i === 0 ? j : j === 0 ? i : 0)));
  for (let i = 1; i <= x.length; i++) for (let j = 1; j <= y.length; j++) {
    d[i][j] = Math.min(d[i - 1][j] + 1, d[i][j - 1] + 1, d[i - 1][j - 1] + (x[i - 1] === y[j - 1] ? 0 : 1));
    if (i > 1 && j > 1 && x[i - 1] === y[j - 2] && x[i - 2] === y[j - 1]) d[i][j] = Math.min(d[i][j], d[i - 2][j - 2] + 1);
  }
  return d[x.length][y.length];
}
// likelyService is the one listed name a typed name is probably a misspelling of: at most two edits away, and closer than any other.
export function likelyService(typed: string, names: string[]) {
  const name = typed.trim();
  if (name.length < 3) return undefined;
  const ranked = names.map((item) => ({ item, distance: typoDistance(name, item) })).filter(({ distance }) => distance <= 2).sort((a, b) => a.distance - b.distance);
  if (ranked.length === 0 || (ranked.length > 1 && ranked[1].distance === ranked[0].distance)) return undefined;
  return ranked[0].item;
}

// One agent's form. It is keyed by agent name, so each agent keeps its own unsaved edits and test state. named says which
// agent it is for, where that is not the page's own name.
export function AgentHarnessSettings({ csrf, snapshot: full, agentName, setSnapshot, named }: AgentProps) {
  const agents = full.agents ?? [];
  const snapshot = scopeView(full, agentName);
  const [provider, setProvider] = useState(snapshot.settings?.provider || '');
  const [model, setModel] = useState(snapshot.settings?.model || '');
  const [manual, setManual] = useState(false);
  // Set when the operator picks Other in the AI service list, so the name is typed.
  const [otherService, setOtherService] = useState(false);
  const [apiKey, setApiKey] = useState('');
  const [error, setError] = useState('');
  const [pending, setPending] = useState<'' | 'Testing' | 'Saving'>('');
  const [testingAgain, setTestingAgain] = useState(false);
  const preselected = useRef(false);
  // The model the form started from when the helper's first model was preselected; it is not an edit by the operator.
  const [preset, setPreset] = useState<WorkerModel>();
  // Aborted on unmount, so the page stops watching a running check. The check itself goes on.
  const lifetime = useRef<AbortController | null>(null);
  useEffect(() => {
    const controller = new AbortController();
    lifetime.current = controller;
    return () => controller.abort();
  }, []);
  // With nothing saved, start from the Worker's first model once it reports one.
  useEffect(() => {
    const first = snapshot.worker_models?.[0];
    if (preselected.current || snapshot.settings.provider || !first) return;
    preselected.current = true;
    setProvider((current) => current || first.provider); setModel((current) => current || first.model);
    setPreset(first);
  }, [snapshot]);

  const settings = snapshot.settings;
  const workerModels = snapshot.worker_models ?? [];
  const keyOffered = Boolean(provider) && (snapshot.api_key_providers ?? []).includes(provider);
  const savedKey = snapshot.saved_keys?.find((item) => item.provider === provider);
  // Keys are stored per provider, so another agent that uses the same provider shares this key.
  const sharedWith = keyOffered ? agents.filter((item) => item.name !== agentName && (item.api_key_providers ?? []).includes(provider)).map((item) => item.label) : [];
  const dirty = provider !== (settings?.provider || '') || model !== (settings?.model || '') || (keyOffered && apiKey !== '');
  // A first-time form that still shows only the preselected model has nothing for the operator to save yet.
  const untouched = !settings?.provider && apiKey === '' && preset !== undefined && provider === preset.provider && model === preset.model;
  const canCheck = !pending && Boolean(settings) && provider.trim() !== '' && model.trim() !== '';
  const confirmReason = pending ? 'Saving or testing. Please wait.' : !snapshot.worker_online ? "The compute is not connected, so this model cannot be used yet. Check that the compute is online."
    : dirty ? 'You have unsaved changes. Press the button above to save, test and use them.'
    : '';
  const checkReason = pending ? 'Saving or testing. Please wait.' : !settings ? 'Loading settings.' : 'Choose an AI service and a model to test.';
  const providerNames = [...new Set(workerModels.map((item) => item.provider))];
  // With reported names the helper's list is the choice. Until it reports, the known services are offered. A typed service is one picked as Other or one not in that list.
  const pickList = providerNames.length > 0;
  const services = pickList ? providerNames : knownServices;
  const typedProvider = otherService || (provider !== '' && !services.includes(provider));
  // A typo is common, so an unlisted service gets a hint. It is still allowed: local or self-hosted services are valid.
  const unlistedProvider = typedProvider && pickList && provider.trim() !== '' && !providerNames.includes(provider.trim());
  const suggestedService = unlistedProvider ? likelyService(provider, providerNames) : undefined;
  // The Model list shows the chosen service's models. A service the Worker does not report, or none yet, gets every model, so a saved name never hides the list.
  const serviceReported = providerNames.includes(provider);
  const listedModels = workerModels.map((item, index) => ({ item, index })).filter(({ item }) => !serviceReported || item.provider === provider);
  const modelIndex = workerModels.findIndex((item) => item.provider === provider && item.model === model);
  const showModelSelect = workerModels.length > 0;
  const showModelInput = !showModelSelect || manual || modelIndex < 0;
  const noneReady = agents.length > 1 && !agents.some((item) => item.ready);

  // Writes this agent's part of the snapshot only.
  const commit = (change: (scoped: Snapshot) => Snapshot) => setSnapshot((previous) => previous && mergeView(previous, agentName, change(scopeView(previous, agentName))));
  const update = (next: Settings) => commit((previous) => ({ ...previous, settings: next, execution_ready: previous.execution_ready && (next.confirmed || !!next.in_use) }));
  const run = async (task: () => Promise<void>, action: 'Saving' | 'Testing' = 'Saving') => {
    setPending(action); setError('');
    try { await task(); } catch (cause) { if (!lifetime.current?.signal.aborted) setError(cause instanceof TypeError ? 'Could not reach Factory. Check your connection, then try again.' : (cause as Error).message); } finally { setPending(''); }
  };
  const send = (body: Record<string, unknown>) => sendSettings(csrf, agentName, body);
  const awaitCheck = (validation: number, signal: AbortSignal) => watchCheck(agentName, validation, signal, (scoped) => commit(() => scoped));
  // One press saves and tests. The server puts the model to use once the test passes, also when this page is gone.
  const saveAndCheck = () => void run(async () => {
    const signal = lifetime.current?.signal;
    if (!settings || !signal) return;
    setTestingAgain(retest);
    let current = settings;
    if (dirty) {
      current = await send({ action: 'save', revision: current.revision, validation: current.validation, provider, model, ...(keyOffered && apiKey ? { api_key: apiKey } : {}) });
      update(current);
      if (keyOffered && apiKey) { setApiKey(''); markKeySaved(provider); }
      if (current.confirmed) return;
    }
    const tested = await send({ action: 'validate', use: true, revision: current.revision, validation: current.validation });
    update(tested);
    await awaitCheck(tested.validation, signal);
  }, 'Testing');
  const markKeySaved = (name: string, removed = false) => setSnapshot((previous) => previous ? { ...previous, saved_keys: [...(previous.saved_keys ?? []).filter((item) => item.provider !== name), ...(removed ? [] : [{ provider: name, saved_at: new Date().toISOString() }])] } : previous);
  const removeKey = () => void run(async () => {
    if (!settings || !savedKey) return;
    const current = await send({ action: 'save', revision: settings.revision, validation: settings.validation, provider: settings.provider, model: settings.model, remove_key: true });
    update(current); markKeySaved(current.provider, true); setApiKey('');
  });
  const confirm = () => void run(async () => {
    if (!settings) return;
    update(await send({ action: 'confirm', revision: settings.revision, validation: settings.validation }));
  });
  // Choosing a service starts from its first model; Other clears the fields so the name can be typed.
  const chooseService = (value: string) => {
    setManual(false);
    if (value === 'other') { setOtherService(true); setProvider(''); setModel(''); return; }
    setOtherService(false);
    setProvider(value); setModel(workerModels.find((item) => item.provider === value)?.model ?? '');
  };
  const chooseModel = (value: string) => {
    if (value === 'other') { setManual(true); return; }
    const item = workerModels[Number(value)];
    if (!item) return;
    setManual(false); setOtherService(false); setProvider(item.provider); setModel(item.model);
  };
  const agentLabel = named ? agents.find((item) => item.name === agentName)?.label : undefined;
  const failure = settings?.status === 'failed' && !dirty ? checkFailure(settings, keyOffered) : '';
  const status = pending ? pending : !settings?.model && !model && !settings?.in_use ? 'Not tested' : settings?.status === 'pending' ? 'Testing'
    : dirty && !untouched ? 'Unsaved'
    : settings?.confirmed ? snapshot.execution_ready ? 'In use' : 'Blocked'
    : settings?.status === 'passed' ? 'Passed'
    : settings?.status === 'failed' ? 'Failed' : 'Not tested';
  const retest = pending === 'Testing' ? testingAgain : status === 'In use' || status === 'Passed';
  // A test's result is read once when it arrives; the first status shown when the page opens is not.
  const spoken = useRef(status);
  useEffect(() => {
    if (spoken.current === status) return;
    spoken.current = status;
    const who = agentLabel ? agentLabel + ': ' : '';
    if (status === 'Failed') announce(`${who}Model test failed. ${failure}`, 'assertive');
    else if (status === 'Passed' || status === 'In use') announce(who + status);
  }, [status, failure, agentLabel]);
  useAnnounce(error, 'assertive');
  // The state stands beside the model it is about.
  const state = <span className="model-status"><span className="visually-hidden">Model status: {agentLabel && agentLabel + ': '}</span><span data-message="note" className="model-state" data-state={status}>{status}</span></span>;
  return <>
    {!snapshot.worker_online && status !== 'Blocked' && status !== 'Passed' && <p className="model-offline"><Icon name="warning"/>The compute is offline. Start it to test models.</p>}
    <form className="harness-form" onSubmit={(event) => { event.preventDefault(); saveAndCheck(); }}>
      <label htmlFor="harness-provider-choice">AI service</label>
      <Select listboxLabel="AI service" id="harness-provider-choice" value={typedProvider ? 'other' : provider} onChange={(event) => chooseService(event.target.value)}>
        {!provider && <option value="" disabled>Choose a service</option>}
        {services.map((name) => <option key={name} value={name}>{serviceLabel(name)}</option>)}
        <option value="other">Other (type a name)</option>
      </Select>
      {typedProvider && <>
        <label htmlFor="harness-provider">Other AI service</label>
        <input id="harness-provider" list="harness-provider-names" value={provider} onChange={(event) => setProvider(event.target.value)} required maxLength={128} placeholder="For example: local" aria-describedby={unlistedProvider ? 'harness-provider-hint' : undefined} />
        <datalist id="harness-provider-names">{services.map((name) => <option key={name} value={name} />)}</datalist>
        {unlistedProvider && <p id="harness-provider-hint" className="muted">The compute does not list an AI service named &quot;{provider.trim()}&quot;. It lists: {providerNames.map(serviceLabel).join(', ')}. To use one of those, choose it under AI service. Keep this name only for a local or self-hosted service.</p>}
        {suggestedService && <p className="service-suggestion">Did you mean {serviceLabel(suggestedService)}? <button type="button" className="secondary" onClick={() => { const keep = workerModels.some((item) => item.provider === suggestedService && item.model === model.trim()); const typed = model.trim(); chooseService(suggestedService); if (keep) setModel(typed); }}>Use {serviceLabel(suggestedService)}</button></p>}
      </>}
      {showModelSelect && <>
        <div className="label-hint"><label htmlFor="harness-choice">Model</label>{state}</div>
        <Select listboxLabel="Model" id="harness-choice" value={manual || modelIndex < 0 ? 'other' : String(modelIndex)} onChange={(event) => chooseModel(event.target.value)}>
          {listedModels.map(({ item, index }) => <option key={`${item.provider}/${item.model}`} value={String(index)}>{serviceReported ? item.model : `${serviceLabel(item.provider)} — ${item.model}`}</option>)}
          <option value="other">Type a different model…</option>
        </Select>
      </>}
      {showModelInput && <>
        <div className="label-hint"><label htmlFor="harness-model">Model name</label><Hint id="harness-model-help" label="About model names">Use the name from your AI service's list of models.</Hint>{!showModelSelect && state}</div>
        <input id="harness-model" value={model} onChange={(event) => setModel(event.target.value)} required maxLength={128} placeholder="Paste the model's name" aria-describedby="harness-model-help" />
      </>}
      {keyOffered && <>
        <div className="label-hint"><label htmlFor="harness-api-key">API key for {serviceLabel(provider)}</label><Hint id="key-info" label="About API keys">An API key is a private code that lets your agent use your AI account. Factory encrypts it, never shows it again and shares it only with its compute.</Hint></div>
        <input id="harness-api-key" type="password" autoComplete="off" spellCheck={false} value={apiKey} onChange={(event) => setApiKey(event.target.value.trim())} maxLength={512} placeholder={savedKey ? '••••••••' : 'Paste your API key'} aria-describedby="key-info harness-api-key-help" />
        <div className="harness-key">
          <p id="harness-api-key-help" className="muted">{savedKey && <Icon name="key"/>}<span>{withLinks(savedKey
            ? `Saved ${savedDate(new Date(savedKey.saved_at))}`
            : snapshot.signed_in ? 'Signed in on the compute. No key needed.' : provider === 'openai' ? "Get a key at platform.openai.com." : "No key. Uses the server’s own sign-in, if any.")}</span></p>
          {savedKey && provider === settings?.provider && <button type="button" className="danger-text" disabled={Boolean(pending)} onClick={removeKey}>Remove saved key</button>}
        </div>
        {sharedWith.length > 0 && <p className="muted">Removing or replacing this key also affects {sharedWith.join(', ')}.</p>}
      </>}
      {!canCheck && !pending && <p className="muted">{checkReason}</p>}
      <div className="actions harness-test"><button type="submit" className={retest ? 'secondary' : undefined} disabled={!canCheck} aria-describedby="model-test">{retest ? 'Test again' : 'Use this model'}{agentLabel ? ` for ${agentLabel}` : ''}</button>
        <span className="label-hint muted"><span>{settings?.checked_at && <><time dateTime={settings.checked_at} title={new Date(settings.checked_at).toLocaleString()}>Tested {longAge(Date.parse(settings.checked_at))}</time> · </>}May cost a little</span>
          <Hint id="model-test" label="About model tests">The test sends your AI service one message, which it may charge for. Tests use no tools and change no files. A passing test does not guarantee that later tasks will succeed. Running tasks keep their original model.</Hint></span>
      </div>
    </form>
    {status === 'Blocked' && <p className="error">Check that the compute is online and signed in.</p>}
    {noneReady && <p className="error">Set up at least one agent to start tasks.</p>}
    {failure && <p className="error">{withLinks(failure)}</p>}
    {failure && <p className="muted">{settings?.in_use ? `New tasks keep using ${settings.in_use.model || 'Harness default'}.` : 'New tasks wait until a model passes.'}</p>}
    {settings?.status === 'passed' && !settings.confirmed && <>
      <div className="actions"><button type="button" disabled={Boolean(confirmReason)} onClick={confirm}>Use this model for new work</button></div>
      {confirmReason && <p className="muted">{confirmReason}</p>}
    </>}
    {error && <p className="error" data-message="error">{error}</p>}
  </>;
}

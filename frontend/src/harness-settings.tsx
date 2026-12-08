import { useEffect, useState } from 'react';

type Settings = { revision: number; validation: number; provider: string; model: string; status: string; confirmed: boolean; checked_at?: string; failure_reason?: string };
type WorkerModel = { provider: string; model: string };
type Snapshot = { settings: Settings; worker_online: boolean; execution_ready: boolean; worker_models: WorkerModel[] };

const failureMessages: Record<string, (provider: string, model: string) => string> = {
  credentials_unavailable: (provider) => `The Worker has no credentials for ${provider}. For Claude Code, sign in with claude on this machine and run make up again. For Pi, put the key itself in the Worker's Pi models.json or auth.json and run make up again.`,
  authentication_rejected: () => 'The provider rejected the Worker\'s credentials. Sign in again or replace the key, then run make up.',
  model_unavailable: (provider, model) => `${provider} does not offer ${model}. Pick a model from the list.`,
  provider_unreachable: (provider) => `The Worker could not reach ${provider}. Check the provider address and the Worker's network.`,
  timeout: () => 'The provider did not answer in time.',
  unknown_provider: (provider) => `The Worker's coding agent has no provider named ${provider}.`,
};
const unknownFailure = 'Check failed. Run make logs and look at the worker lines.';

export function HarnessSettings({ csrf }: { csrf: string }) {
  const [snapshot, setSnapshot] = useState<Snapshot>();
  const [provider, setProvider] = useState('');
  const [model, setModel] = useState('');
  const [manual, setManual] = useState(false);
  const [error, setError] = useState('');
  const [pending, setPending] = useState(false);
  useEffect(() => {
    const controller = new AbortController();
    let initialized = false;
    let preselected = false;
    const refresh = async () => {
      try {
        const response = await fetch('/ui/api/v1/harness', { signal: controller.signal, cache: 'no-store', credentials: 'same-origin' });
        if (!response.ok) throw new Error(`Settings unavailable (${response.status}).`);
        const value: Snapshot = await response.json();
        if (!controller.signal.aborted) {
          setSnapshot(value);
          if (!initialized) { setProvider(value.settings.provider || ''); setModel(value.settings.model || ''); initialized = true; }
          // With nothing saved, start from the Worker's first model once it reports one.
          const first = value.worker_models?.[0];
          if (!preselected && !value.settings.provider && first) {
            setProvider((current) => current || first.provider); setModel((current) => current || first.model);
            preselected = true;
          }
        }
      } catch (cause) { if (!controller.signal.aborted) setError((cause as Error).message); }
    };
    void refresh();
    const timer = window.setInterval(() => void refresh(), 3000);
    return () => { controller.abort(); window.clearInterval(timer); };
  }, [csrf]);
  const settings = snapshot?.settings;
  const workerModels = snapshot?.worker_models ?? [];
  const dirty = provider !== (settings?.provider || '') || model !== (settings?.model || '');
  const listIndex = workerModels.findIndex((item) => item.provider === provider && item.model === model);
  const showInputs = workerModels.length === 0 || listIndex < 0 || manual;
  const canCheck = !pending && Boolean(settings) && provider.trim() !== '' && model.trim() !== '';
  const confirmReason = pending ? 'Working...' : !snapshot?.worker_online ? 'The Worker is not reporting.'
    : dirty ? 'Save and check the new configuration first.'
    : settings?.confirmed ? 'Already confirmed for new work.'
    : settings?.status !== 'passed' ? 'Run a passing check first.'
    : '';

  const send = async (body: Record<string, unknown>): Promise<Settings> => {
    const response = await fetch('/ui/api/v1/harness', { method: 'POST', credentials: 'same-origin', headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': csrf }, body: JSON.stringify(body) });
    const value = await response.json();
    if (!response.ok) throw new Error(value.error?.message || 'Settings could not be updated.');
    return value as Settings;
  };
  const update = (next: Settings) => setSnapshot((previous) => previous ? { ...previous, settings: next, execution_ready: false } : previous);
  const run = async (task: () => Promise<void>) => {
    setPending(true); setError('');
    try { await task(); } catch (cause) { setError((cause as Error).message); } finally { setPending(false); }
  };
  const saveAndCheck = () => void run(async () => {
    if (!settings) return;
    let current = settings;
    if (dirty) { current = await send({ action: 'save', revision: current.revision, validation: current.validation, provider, model }); update(current); }
    update(await send({ action: 'validate', revision: current.revision, validation: current.validation }));
  });
  const confirm = () => void run(async () => {
    if (!settings) return;
    update(await send({ action: 'confirm', revision: settings.revision, validation: settings.validation }));
  });
  const chooseModel = (value: string) => {
    if (value === 'other') { setManual(true); return; }
    const item = workerModels[Number(value)];
    if (!item) return;
    setManual(false); setProvider(item.provider); setModel(item.model);
  };
  const failure = settings?.status === 'failed' && !dirty ? (failureMessages[settings.failure_reason ?? '']?.(settings.provider, settings.model) ?? unknownFailure) : '';
  return <section className="panel narrow" aria-labelledby="harness-title">
    <p className="eyebrow">WORKER CONFIGURATION</p><h1 id="harness-title">Harness settings</h1>
    <p>Choose the model the Worker's coding agent uses. Credentials stay in the Worker's private configuration. Do not enter keys here.</p>
    {!snapshot && !error && <p role="status">Loading settings...</p>}
    <form className="harness-form" onSubmit={(event) => { event.preventDefault(); saveAndCheck(); }}>
      {workerModels.length > 0 && <>
        <label htmlFor="harness-choice">Model</label>
        <select id="harness-choice" value={manual || listIndex < 0 ? 'other' : String(listIndex)} onChange={(event) => chooseModel(event.target.value)}>
          {workerModels.map((item, index) => <option key={`${item.provider}/${item.model}`} value={String(index)}>{`${item.provider} / ${item.model}`}</option>)}
          <option value="other">Other…</option>
        </select>
      </>}
      {showInputs && <>
        <label htmlFor="harness-provider">Provider ID</label><input id="harness-provider" value={provider} onChange={(event) => setProvider(event.target.value)} required maxLength={128} placeholder="Provider ID installed on the Worker" />
        <label htmlFor="harness-model">Model ID</label><input id="harness-model" value={model} onChange={(event) => setModel(event.target.value)} required maxLength={128} placeholder="Model ID the Worker's coding agent accepts" />
      </>}
      <p className="muted">Changing the model pauses new tasks until the new model passes a check and you confirm it. Running tasks keep their model.</p>
      {!canCheck && <p className="muted">{!settings ? 'Loading settings.' : pending ? 'Working...' : 'Enter a provider and model to check.'}</p>}
      <div className="actions"><button type="submit" disabled={!canCheck}>Save and check</button></div>
      <p className="muted">{dirty ? 'Saves your changes, then checks the Worker.' : 'No changes to save. The check runs against the saved configuration.'}</p>
    </form>
    <h2>Connection readiness</h2>
    <p role="status">{dirty ? 'Unsaved changes. Save and check to test this configuration.' : settings?.confirmed && snapshot?.execution_ready ? 'Confirmed for new work' : settings?.status === 'passed' ? 'Connection validated. Use this model for new work to allow jobs.' : settings?.status === 'pending' ? 'Waiting for the Worker to validate the connection...' : settings?.status === 'failed' ? 'Connection check failed.' : 'Not validated'}</p>
    {failure && <p className="error">{failure}</p>}
    <p>Worker: {snapshot?.worker_online ? 'online' : 'not reporting'}. {settings?.checked_at && `Last check: ${new Date(settings.checked_at).toLocaleString()}.`}</p>
    <p className="muted">A check sends the model one short request with no tools, which may use a little quota. It does not run a task or change files, and it shows the model was reachable at that moment, not that later work will succeed.</p>
    <div className="actions"><button type="button" disabled={Boolean(confirmReason)} onClick={confirm}>Use this model for new work</button></div>
    {confirmReason && <p className="muted">{confirmReason}</p>}
    <p className="error" role="alert">{error}</p>
  </section>;
}

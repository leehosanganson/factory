import { useEffect, useRef, useState } from 'react';

type Settings = { revision: number; validation: number; provider: string; model: string; status: string; confirmed: boolean; checked_at?: string; failure_reason?: string };
type WorkerModel = { provider: string; model: string };
type SavedKey = { provider: string; saved_at: string };
type Snapshot = { settings: Settings; worker_online: boolean; execution_ready: boolean; worker_models: WorkerModel[]; saved_keys?: SavedKey[]; api_key_providers?: string[] };

const failureMessages: Record<string, (provider: string, model: string) => string> = {
  credentials_unavailable: (provider) => provider === 'openai' ? 'The Worker has no OpenAI key. Create a key at platform.openai.com, paste it in the API key box, and save.' : `The Worker has no login or key for ${provider}. If this page shows an API key box, paste your key there and save. Otherwise, for Claude Code, sign in with claude on this computer, then restart the Worker with make up. For Pi, add the key to the Worker's Pi models.json or auth.json file, then restart the Worker with make up.`,
  authentication_rejected: (provider) => `${provider} did not accept the Worker's login or key. Replace the API key, or ask whoever runs Factory to sign the Worker in again. Then test this model again.`,
  model_unavailable: (provider, model) => `${provider} does not offer ${model}. Pick a different model from the list, then test it.`,
  provider_unreachable: (provider) => `The Worker could not connect to ${provider}. Check the Worker's internet connection and the AI service address, then test again.`,
  timeout: (provider) => `${provider} took too long to answer. Wait a few minutes, then test again.`,
  unknown_provider: (provider) => `The Worker does not know an AI service named ${provider}. Choose one of its models in the Model list, or correct the AI service name.`,
};
const unknownFailure = 'The test failed for an unknown reason. Run make logs, look at the worker lines, then test again.';

// Turns a failed API response into a sentence that says what to do next.
function explainFailure(status: number, code: string | undefined, message: string | undefined): string {
  if (status === 409 && code === 'not_ready') return 'Test this model first. It can be used only after a passing test, with the Worker connected.';
  if (status === 409) return 'These settings changed in another window. Reload this page, then try again.';
  if (status === 400 && message?.includes('API key')) return message;
  if (status === 400) return 'Names must start with a letter or digit and use only letters, digits, dots, underscores, slashes, and dashes. Pick a name from the list if you are unsure.';
  if (status === 503 && message?.includes('API key')) return message;
  if (status === 503) return 'Factory could not save your settings. Wait a moment, then try again.';
  return message || 'Something went wrong. Try again.';
}

export function HarnessSettings({ csrf }: { csrf: string }) {
  const [snapshot, setSnapshot] = useState<Snapshot>();
  const [provider, setProvider] = useState('');
  const [model, setModel] = useState('');
  const [manual, setManual] = useState(false);
  const [apiKey, setApiKey] = useState('');
  const [error, setError] = useState('');
  const [pending, setPending] = useState(false);
  const [wasInUse, setWasInUse] = useState(false);
  // Aborted on unmount, so a running check stops polling and never confirms.
  const lifetime = useRef<AbortController | null>(null);
  useEffect(() => {
    const controller = new AbortController();
    lifetime.current = controller;
    return () => controller.abort();
  }, []);
  useEffect(() => {
    const controller = new AbortController();
    let initialized = false;
    let preselected = false;
    const refresh = async () => {
      try {
        const response = await fetch('/ui/api/v1/harness', { signal: controller.signal, cache: 'no-store', credentials: 'same-origin' });
        if (!response.ok) throw new Error(`Could not load AI model settings (error ${response.status}). Refresh the page to try again.`);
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
      } catch (cause) {
        // A background refresh never replaces a more specific message, such as a check's result.
        const message = cause instanceof TypeError ? 'Could not reach Factory. Check your connection, then refresh the page.' : (cause as Error).message;
        if (!controller.signal.aborted) setError((current) => current || message);
      }
    };
    void refresh();
    const timer = window.setInterval(() => void refresh(), 3000);
    return () => { controller.abort(); window.clearInterval(timer); };
  }, [csrf]);
  const settings = snapshot?.settings;
  const workerModels = snapshot?.worker_models ?? [];
  const keyOffered = Boolean(provider) && (snapshot?.api_key_providers ?? []).includes(provider);
  const savedKey = snapshot?.saved_keys?.find((item) => item.provider === provider);
  const dirty = provider !== (settings?.provider || '') || model !== (settings?.model || '') || (keyOffered && apiKey !== '');
  const listIndex = workerModels.findIndex((item) => item.provider === provider && item.model === model);
  const showInputs = workerModels.length === 0 || listIndex < 0 || manual;
  const canCheck = !pending && Boolean(settings) && provider.trim() !== '' && model.trim() !== '';
  const confirmReason = pending ? 'Saving or testing. Please wait.' : !snapshot?.worker_online ? 'The Worker is not connected, so this model cannot be used yet. Check that the Worker is running.'
    : dirty ? 'You have unsaved changes. Press the button above to save, test and use them.'
    : '';
  const checkReason = pending ? 'Saving or testing. Please wait.' : !settings ? 'Loading settings.' : 'Choose an AI service and a model to test.';
  const providerNames = [...new Set(workerModels.map((item) => item.provider))];
  // A typo is common, so an unlisted service gets a hint. It is still allowed: local or self-hosted services are valid.
  const unlistedProvider = showInputs && providerNames.length > 0 && provider.trim() !== '' && !providerNames.includes(provider.trim());

  const send = async (body: Record<string, unknown>): Promise<Settings> => {
    const response = await fetch('/ui/api/v1/harness', { method: 'POST', credentials: 'same-origin', headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': csrf }, body: JSON.stringify(body) });
    const value = await response.json().catch(() => ({}));
    if (!response.ok) throw new Error(explainFailure(response.status, value.error?.code, value.error?.message));
    return value as Settings;
  };
  const update = (next: Settings) => setSnapshot((previous) => previous ? { ...previous, settings: next, execution_ready: false } : previous);
  const run = async (task: () => Promise<void>) => {
    setPending(true); setError('');
    try { await task(); } catch (cause) { if (!lifetime.current?.signal.aborted) setError(cause instanceof TypeError ? 'Could not reach Factory. Check your connection, then try again.' : (cause as Error).message); } finally { setPending(false); }
  };
  // Resolves after ms, or rejects at once if the page unmounts first.
  const pause = (ms: number, signal: AbortSignal) => new Promise<void>((resolve, reject) => {
    if (signal.aborted) { reject(new DOMException('Aborted', 'AbortError')); return; }
    const timer = window.setTimeout(() => { signal.removeEventListener('abort', onAbort); resolve(); }, ms);
    const onAbort = () => { window.clearTimeout(timer); reject(new DOMException('Aborted', 'AbortError')); };
    signal.addEventListener('abort', onAbort, { once: true });
  });
  // A check can fail for a moment, so it is retried before the result is called unknown.
  const fetchCheck = async (signal: AbortSignal): Promise<Snapshot> => {
    for (let attempt = 1; ; attempt++) {
      try {
        const response = await fetch('/ui/api/v1/harness', { signal, cache: 'no-store', credentials: 'same-origin' });
        if (!response.ok) throw new Error(`Could not load AI model settings (error ${response.status}).`);
        return await response.json();
      } catch (cause) {
        if (signal.aborted) throw cause;
        if (attempt === 3) throw new Error('Could not check the test result. The test may still be running; its result will appear after you refresh the page.');
        await pause(attempt * 1000, signal);
      }
    }
  };
  // The Worker answers a test later, so wait for its result before the confirm step.
  const awaitCheck = async (validation: number, signal: AbortSignal): Promise<Settings | undefined> => {
    for (let attempt = 0; attempt < 120; attempt++) {
      await pause(1000, signal);
      const value = await fetchCheck(signal);
      if (signal.aborted) return undefined;
      setSnapshot(value);
      if (value.settings.validation !== validation) throw new Error('A newer test started, perhaps from another window. Its result appears below.');
      if (value.settings.status !== 'pending') return value.settings;
    }
    throw new Error('The test is still running. This page updates when it finishes.');
  };
  // One press saves, tests and, only after a passed test, confirms the model for new work.
  const saveAndCheck = () => void run(async () => {
    const signal = lifetime.current?.signal;
    if (!settings || !signal) return;
    setWasInUse(settings.confirmed);
    let current = settings;
    if (dirty) {
      current = await send({ action: 'save', revision: current.revision, validation: current.validation, provider, model, ...(keyOffered && apiKey ? { api_key: apiKey } : {}) });
      update(current);
      if (keyOffered && apiKey) { setApiKey(''); markKeySaved(provider); }
    }
    const tested = await send({ action: 'validate', revision: current.revision, validation: current.validation });
    update(tested);
    const result = await awaitCheck(tested.validation, signal);
    if (result?.status === 'passed' && !signal.aborted) update(await send({ action: 'confirm', revision: result.revision, validation: result.validation }));
  });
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
  const chooseModel = (value: string) => {
    if (value === 'other') { setManual(true); return; }
    const item = workerModels[Number(value)];
    if (!item) return;
    setManual(false); setProvider(item.provider); setModel(item.model);
  };
  const failure = settings?.status === 'failed' && !dirty ? (failureMessages[settings.failure_reason ?? '']?.(settings.provider, settings.model) ?? unknownFailure) : '';
  const status = dirty ? 'You have unsaved changes. Save and test them to check this model.'
    : settings?.confirmed && snapshot?.execution_ready ? `Ready. New tasks use ${settings.provider} / ${settings.model}.`
    : settings?.confirmed ? 'Confirmed, but new tasks are still blocked. The Worker may be stopped, or not ready yet (for example, its login or key is missing). Check that it is running; this page updates on its own.'
    : settings?.status === 'passed' ? 'The test passed, but this model is not in use yet. Use the button below to confirm it.'
    : settings?.status === 'pending' ? 'Testing this model now. This page updates when the test finishes.'
    : settings?.status === 'failed' ? 'The test failed. Read the reason below, fix it, then test again.'
    : 'Not in use yet. Press the button to save, test and use this model.';
  return <section className="panel narrow" aria-labelledby="harness-title">
    <p className="eyebrow">AI model setup</p><h1 id="harness-title">AI model settings</h1>
    <p>Choose the AI model that Factory's Worker uses to carry out your tasks.{keyOffered ? ' You can paste an API key (a password-like code from your AI service) below. Factory stores it encrypted and gives it only to the Worker.' : ' This AI service reads its login or key on the Worker\'s own computer, so do not paste them here.'}</p>
    {!snapshot && !error && <p role="status">Loading settings...</p>}
    <form className="harness-form" onSubmit={(event) => { event.preventDefault(); saveAndCheck(); }}>
      {workerModels.length > 0 && <>
        <label htmlFor="harness-choice">Model</label>
        <select id="harness-choice" value={manual || listIndex < 0 ? 'other' : String(listIndex)} onChange={(event) => chooseModel(event.target.value)}>
          {workerModels.map((item, index) => <option key={`${item.provider}/${item.model}`} value={String(index)}>{`${item.provider} / ${item.model}`}</option>)}
          <option value="other">Type a different model…</option>
        </select>
      </>}
      {showInputs && <>
        <label htmlFor="harness-provider">AI service name</label><input id="harness-provider" list="harness-provider-names" value={provider} onChange={(event) => setProvider(event.target.value)} required maxLength={128} placeholder="For example: local" aria-describedby={unlistedProvider ? 'harness-provider-hint' : undefined} />
        <datalist id="harness-provider-names">{providerNames.map((name) => <option key={name} value={name} />)}</datalist>
        {unlistedProvider && <p id="harness-provider-hint" className="muted">The Worker does not report an AI service named &quot;{provider.trim()}&quot;. It reports: {providerNames.join(', ')}. Check the spelling, or keep this name only for a local or self-hosted service.</p>}
        <label htmlFor="harness-model">Model name</label><input id="harness-model" value={model} onChange={(event) => setModel(event.target.value)} required maxLength={128} placeholder="For example: safe-model" />
      </>}
      {keyOffered && <>
        <label htmlFor="harness-api-key">API key for {provider}</label>
        <input id="harness-api-key" type="password" autoComplete="off" spellCheck={false} value={apiKey} onChange={(event) => setApiKey(event.target.value.trim())} maxLength={512} placeholder={savedKey ? 'Paste a new key to replace the saved one' : 'Paste your API key'} aria-describedby="harness-api-key-help" />
        <p id="harness-api-key-help" className="muted">{savedKey
          ? `A key is saved (since ${new Date(savedKey.saved_at).toLocaleDateString()}). It is never shown again. Leave this box empty to keep it.`
          : provider === 'openai' ? 'No key saved. The Worker needs one: create a key at platform.openai.com.' : 'No key saved. Without one, the Worker uses its own sign-in, if it has one.'}</p>
        {savedKey && provider === settings?.provider && <div className="actions"><button type="button" className="secondary" disabled={pending} onClick={removeKey}>Remove saved key</button></div>}
      </>}
      <p className="muted">Changing the model pauses new tasks until the new model passes a test and is in use. Tasks already running keep the model they started with.</p>
      {!canCheck && <p className="muted">{checkReason}</p>}
      <div className="actions"><button type="submit" disabled={!canCheck}>Save, test and use this model</button></div>
      <p className="muted">{dirty ? 'Saves your changes, tests the model, and uses it for new work if the test passes.' : 'Tests the saved model again, and uses it for new work if the test passes.'}</p>
    </form>
    <h2>Status</h2>
    <p role="status" className={settings?.confirmed && snapshot?.execution_ready && !dirty ? 'harness-ready' : undefined}>{status}</p>
    {failure && <p className="error">{failure}</p>}
    {failure && <p className="muted">{wasInUse ? 'The model that was in use before this test is paused too. New tasks wait until a model passes its test and is in use again.' : 'New tasks wait until a model passes its test and is in use.'}</p>}
    <p>Worker: {snapshot?.worker_online ? 'connected' : 'not connected'}. {settings?.checked_at && `Last test: ${new Date(settings.checked_at).toLocaleString()}.`}</p>
    <p className="muted">A test sends the model one short message and allows no tools. It may use a small amount of your AI account's usage. It does not run a task or change any files. A passing test shows the model answered at that moment; it does not guarantee that later tasks will succeed.</p>
    {settings?.status === 'passed' && !settings.confirmed && <>
      <div className="actions"><button type="button" disabled={Boolean(confirmReason)} onClick={confirm}>Use this model for new work</button></div>
      {confirmReason && <p className="muted">{confirmReason}</p>}
    </>}
    <p className="error" role="alert">{error}</p>
  </section>;
}

import { useEffect, useState } from 'react';

type Settings = { revision: number; validation: number; provider: string; model: string; status: string; confirmed: boolean; checked_at?: string };
type Snapshot = { settings: Settings; worker_online: boolean; execution_ready: boolean };

export function HarnessSettings({ csrf }: { csrf: string }) {
  const [snapshot, setSnapshot] = useState<Snapshot>();
  const [provider, setProvider] = useState('');
  const [model, setModel] = useState('');
  const [error, setError] = useState('');
  const [pending, setPending] = useState(false);
  useEffect(() => {
    const controller = new AbortController();
    let initialized = false;
    const refresh = async () => {
      try {
        const response = await fetch('/ui/api/v1/harness', { signal: controller.signal, cache: 'no-store', credentials: 'same-origin' });
        if (!response.ok) throw new Error(`Settings unavailable (${response.status}).`);
        const value: Snapshot = await response.json();
        if (!controller.signal.aborted) {
          setSnapshot(value);
          if (!initialized) { setProvider(value.settings.provider || ''); setModel(value.settings.model || ''); initialized = true; }
        }
      } catch (cause) { if (!controller.signal.aborted) setError((cause as Error).message); }
    };
    void refresh();
    const timer = window.setInterval(() => void refresh(), 3000);
    return () => { controller.abort(); window.clearInterval(timer); };
  }, [csrf]);
  const settings = snapshot?.settings;
  const dirty = provider !== (settings?.provider || '') || model !== (settings?.model || '');
  const action = async (name: string) => {
    if (!settings) return;
    setPending(true); setError('');
    try {
      const response = await fetch('/ui/api/v1/harness', { method: 'POST', credentials: 'same-origin', headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': csrf }, body: JSON.stringify({ action: name, revision: settings.revision, validation: settings.validation, ...(name === 'save' ? { provider, model } : {}) }) });
      const value = await response.json();
      if (!response.ok) throw new Error(value.error?.message || 'Settings could not be updated.');
      setSnapshot((previous) => previous ? { ...previous, settings: value, execution_ready: false } : previous);
    } catch (cause) { setError((cause as Error).message); }
    finally { setPending(false); }
  };
  return <section className="panel narrow" aria-labelledby="harness-title">
    <p className="eyebrow">WORKER CONFIGURATION</p><h1 id="harness-title">Harness settings</h1>
    <p>Choose the provider and model for Pi through A2A. Credentials and custom endpoints stay in the Worker's private Pi configuration. Do not enter keys here.</p>
    {!snapshot && !error && <p role="status">Loading settings...</p>}
    <form onSubmit={(event) => { event.preventDefault(); void action('save'); }}>
      <label htmlFor="harness-provider">Provider ID</label><input id="harness-provider" value={provider} onChange={(event) => setProvider(event.target.value)} required maxLength={128} placeholder="Provider ID installed on the Worker" />
      <label htmlFor="harness-model">Model ID</label><input id="harness-model" value={model} onChange={(event) => setModel(event.target.value)} required maxLength={128} placeholder="Model ID from the Worker's Pi configuration" />
      <p className="muted">Saving blocks new work until this revision passes validation and you confirm readiness. Running jobs keep their original settings.</p>
      <button disabled={pending || !settings || !dirty} type="submit">Save configuration</button>
    </form>
    <h2>Connection readiness</h2>
    <p role="status">{dirty ? 'Unsaved changes. Save before checking readiness.' : settings?.confirmed && snapshot?.execution_ready ? 'Confirmed for new work' : settings?.status === 'passed' ? 'Connection validated. Confirm readiness to allow new work.' : settings?.status === 'pending' ? 'Waiting for the Worker to validate the connection...' : settings?.status === 'failed' ? 'Connection check failed. Check the Worker credentials and model access.' : 'Not validated'}</p>
    <p>Worker: {snapshot?.worker_online ? 'online' : 'not reporting'}. {settings?.checked_at && `Last check: ${new Date(settings.checked_at).toLocaleString()}.`}</p>
    <p className="muted">Check readiness sends one tool-disabled model request and may use provider quota. It does not run a Job or change repository files. If a result is lost, checking again reuses the active request for up to 30 seconds, then starts a new check. A passed check proves access only at that time, not future quota or code correctness.</p>
    <div className="actions"><button type="button" disabled={pending || dirty || !settings?.revision} onClick={() => void action('validate')}>Check readiness</button><button type="button" disabled={pending || dirty || settings?.status !== 'passed' || !snapshot?.worker_online || settings?.confirmed} onClick={() => void action('confirm')}>Confirm readiness</button></div>
    <p className="error" role="alert">{error}</p>
  </section>;
}

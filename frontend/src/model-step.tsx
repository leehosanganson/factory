import { useEffect, useRef, useState } from 'react';
import { useAnnounce } from './announcer';
import { agentHref, chooseModel } from './route';
import { checkFailure, readSettings, sendSettings, watchCheck, type Snapshot } from './harness-settings';

// signedInAgent is the first agent whose computer has its own login for it, and that names a model to start with.
const signedInAgent = (snapshot: Snapshot) => snapshot.agents?.find((agent) => agent.signed_in && agent.worker_models?.length);

// ModelStep is the AI model step of the first steps. An agent that is already signed in on its computer needs one press:
// its model is tested and put to use here. Every other case goes to the agent's page.
export function ModelStep({ csrf, onReady }: { csrf: string; onReady: () => void }) {
  const [agent, setAgent] = useState<ReturnType<typeof signedInAgent>>();
  const [known, setKnown] = useState(false);
  const [pending, setPending] = useState(false);
  const [error, setError] = useState('');
  // Aborted on unmount, so the page stops watching a running test. The test itself goes on.
  const lifetime = useRef<AbortController | null>(null);
  useEffect(() => {
    const controller = new AbortController();
    lifetime.current = controller;
    const read = async () => {
      try {
        const next = signedInAgent(await readSettings(controller.signal));
        if (!controller.signal.aborted) setAgent(next);
      } catch { /* The settings page says what is wrong. */ }
      if (!controller.signal.aborted) setKnown(true);
    };
    void read();
    const timer = window.setInterval(() => void read(), 3000);
    return () => { controller.abort(); window.clearInterval(timer); };
  }, []);
  useAnnounce(error, 'assertive');
  useAnnounce(pending && 'Testing the AI model');
  if (!known) return <div className="setup-model" aria-hidden="true"/>;
  if (!agent) return <a className="setup-primary" href={chooseModel}>Choose an AI model</a>;
  // A model chosen earlier stays the choice.
  const { provider, model } = agent.settings.model ? agent.settings : agent.worker_models![0];
  async function use() {
    const signal = lifetime.current?.signal;
    if (!agent || !signal || pending) return;
    setPending(true);
    setError('');
    try {
      let { revision, validation } = agent.settings;
      if (!agent.settings.model) ({ revision, validation } = await sendSettings(csrf, agent.name, { action: 'save', revision, validation, provider, model }));
      const test = await sendSettings(csrf, agent.name, { action: 'validate', use: true, revision, validation });
      await watchCheck(agent.name, test.validation, signal, ({ settings }) => {
        if (settings.status === 'failed') setError(checkFailure(settings, false));
      });
      onReady();
    } catch (cause) {
      if (!signal.aborted) setError(cause instanceof TypeError ? 'Could not reach Factory. Check your connection, then try again.' : (cause as Error).message);
    } finally {
      if (!signal.aborted) setPending(false);
    }
  }
  return <>
    <div className="setup-model">
      <a href={agentHref(agent.name)}>Another model</a>
      <button type="button" className="setup-primary" aria-disabled={pending} title={model} onClick={() => void use()}>{pending ? 'Testing…' : `Use ${agent.label}`}</button>
    </div>
    {error && <p className="error" data-message="error">{error}</p>}
  </>;
}

import { useEffect, useRef, useState } from 'react';
import { useAnnounce } from './announcer';
import { agentHref, newAgent, setupAgent } from './route';
import { HarnessSettings, sendSettings, useHarness, watchCheck, type AgentView, type Snapshot } from './harness-settings';

export function checkReason(reason?: string) {
  switch (reason) {
    case 'credentials_unavailable': return 'Sign in on the compute.';
    case 'authentication_rejected': return 'Sign in again on the compute.';
    case 'model_unavailable': case 'unknown_provider': return 'Check the harness settings on the compute.';
    case 'provider_unreachable': return 'Check the network connection.';
    case 'quota_exhausted': return "The AI service's limit is reached. Try again later or choose another agent.";
    case 'timeout': return 'The check timed out. Try again.';
    default: return 'Check the harness on the compute.';
  }
}

// A setup also has an agent of its own. Start that one without making a duplicate or replacing a saved choice.
export function availableSetups(snapshot: Snapshot, agent: AgentView) {
  return snapshot.setups?.filter(item => item.harness === (agent.harness || agent.name) && (!agent.worker || item.worker === agent.worker)) ?? [];
}

// A computer's own agent can use a key saved in Factory when the login there does not work. An agent that an admin made has no such form.
export function takesKey({ worker, settings, api_key_providers: providers }: AgentView) {
  return !worker && !!providers?.length && settings.status === 'failed' && ['credentials_unavailable', 'authentication_rejected'].includes(settings.failure_reason ?? '');
}

export function CheckAgent({ agent, csrf, onReady, first }: { agent: AgentView; csrf: string; onReady: () => void; first?: boolean }) {
  const [pending, setPending] = useState(false);
  const [error, setError] = useState('');
  const lifetime = useRef<AbortController | null>(null);
  useEffect(() => {
    const controller = new AbortController();
    lifetime.current = controller;
    return () => controller.abort();
  }, []);
  const checking = pending || agent.settings.status === 'pending';
  useAnnounce(error, 'assertive');
  useAnnounce(first && checking && 'Checking the agent');
  async function use() {
    const signal = lifetime.current?.signal;
    if (!signal || checking) return;
    setPending(true);
    setError('');
    try {
      let { revision, validation } = agent.settings;
      if (!revision) {
        const saved = await sendSettings(csrf, agent.name, { action: 'save', revision });
        if (saved.confirmed) return onReady();
        ({ revision, validation } = saved);
      }
      const test = await sendSettings(csrf, agent.name, { action: 'validate', use: true, revision, validation });
      await watchCheck(agent.name, test.validation, signal, ({ settings }) => {
        if (settings.status === 'failed') setError(checkReason(settings.failure_reason));
      });
      onReady();
    } catch (cause) {
      if (!signal.aborted) setError(cause instanceof TypeError ? 'Could not reach Factory. Try again.' : (cause as Error).message);
    } finally {
      if (!signal.aborted) setPending(false);
    }
  }
  const failure = agent.settings.status === 'failed' && !checking && checkReason(agent.settings.failure_reason);
  return <div className="setup-model">
    <button type="button" className={first ? 'setup-primary' : 'secondary'} aria-disabled={checking} onClick={() => void use()}>
      {checking ? 'Checking…' : first ? `Use ${agent.label}` : failure ? 'Check again' : 'Use agent'}
    </button>
    {(error || failure) && <p className="error" data-message="error">{error || failure}</p>}
    {!checking && takesKey(agent) && <a href={agentHref(agent.name) + '/model'}>Use an API key</a>}
  </div>;
}

export function AgentStep({ csrf, onReady, embedded = false }: { csrf: string; onReady: () => void; embedded?: boolean }) {
  const { snapshot, problem, stale, setSnapshot } = useHarness(csrf, onReady);
  if (!snapshot) return problem || <div className="setup-model" aria-hidden="true"/>;
  const usable = snapshot.setups?.filter(item => !item.reason);
  const only = usable?.length === 1 ? usable[0] : undefined;
  // An admin already made an agent of the only usable program. Its own page checks it again, so nobody makes a second one.
  const made = only && snapshot.agents?.find(item => item.worker === only.worker && item.harness === only.harness);
  if (made) return <>{stale}<a className="main setup-primary" href={agentHref(made.name)}>Set up agent</a></>;
  const agent = only && snapshot.agents?.find(item => item.name === only.harness && availableSetups(snapshot, item).every(setup => !setup.reason));
  if (agent) return <>{stale}<CheckAgent key={agent.name} agent={agent} csrf={csrf} onReady={onReady} first/></>;
  if (embedded && !snapshot.setups) return <HarnessSettings csrf={csrf} snapshot={snapshot} setSnapshot={setSnapshot}/>;
  return <a className="main setup-primary" href={usable?.length || (snapshot.setups && !snapshot.agents?.length) ? newAgent : setupAgent}>Set up agent</a>;
}

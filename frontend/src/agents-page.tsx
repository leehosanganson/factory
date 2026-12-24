import type { AgentChoice } from './agent-field';
import { useAnnounce } from './announcer';
import { ConnectedAgents } from './connected-agents';
import { Face } from './face';
import { IconLink } from './icons';
import { ListError, Page } from './page';

const places = { sandbox: 'In a sandbox on your server', process: 'On your server, without a sandbox' };

// agentFacts says what runs an agent. The server names only well-known AI services, so a chosen model without a
// service name is on another service, not an unknown one.
function agentFacts({ service_label, model, isolation }: AgentChoice) {
  const service = service_label || (model && 'Other AI service');
  return [
    ...(service || model ? [service, model || 'Model not known'] : ['AI service and model not known']),
    isolation ? places[isolation] : 'Where it runs is not known',
  ];
}

// AgentsPage shows everyone what runs each agent, which the admin changes in Settings, and the agents they connected themselves.
// failed means the last read of the session did not work, so whether an agent is ready is no longer known.
export function AgentsPage({ agents = [], operator, csrf, failed, retry }: { agents?: AgentChoice[]; operator: boolean; csrf: string; failed: boolean; retry: () => void }) {
  const message = failed ? 'Factory could not load agents. Check your connection.' : '';
  useAnnounce(message, 'assertive');
  return <Page id="agents" title="Agents" className="settings-page" back={operator && <IconLink className="settings-back" icon="back" label="Back to Settings" href="#settings" />}>
    {failed && <ListError message={message} retry={retry}/>}
    {operator ? <p><a href="#settings/ai-model">Change in AI settings</a></p> : agents.length > 0 && <p className="muted">Only the admin can change these.</p>}
    {agents.length ? <ul className="agent-list" aria-labelledby="agents-title">
      {agents.map(agent => <li key={agent.name}>
        <Face name={agent.label} agent captioned />
        <strong>{agent.label}</strong>
        <span className="agent-state" data-ready={failed ? undefined : agent.ready}>{failed ? 'Status unavailable' : agent.ready ? 'Ready' : 'Not ready'}</span>
        <ul className="agent-facts" aria-label={`What runs ${agent.label}`}>{agentFacts(agent).map(fact => <li key={fact}>{fact}</li>)}</ul>
      </li>)}
    </ul> : <p className="empty">Factory does not know of any agents yet.</p>}
    <ConnectedAgents csrf={csrf}/>
  </Page>;
}

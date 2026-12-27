import { Select } from './select';
import { useEffect, useRef, useState } from 'react';
import { AgentChip, type Thread } from './thread-card';

// AgentChoice is one named agent the server lets a person pick. It has no keys or Worker identity, and it leaves out
// the service, model or place it runs when the server does not know them.
export type AgentChoice = { role?: string; name: string; label: string; initials?: string; program?: string; default_label?: string; ready: boolean; service_label?: string; model?: string; isolation?: 'sandbox' | 'process' };

export function agentLabel(agents: AgentChoice[] | undefined, name?: string) {
  if (!name || name === 'automatic') return 'Any agent';
  return agents?.find(agent => agent.name === name)?.label || name;
}

// agentAtStart finds the agent whose name or ID text starts with, and how much of text that takes. The longest name wins,
// so "Claude Two" is never read as the agent "claude".
export function agentAtStart(agents: AgentChoice[], text: string) {
  const start = text.toLowerCase();
  let found: { agent: AgentChoice; length: number } | undefined;
  for (const agent of agents) for (const alias of [agent.label, agent.name]) {
    if (!alias || alias.length <= (found?.length ?? 0) || !start.startsWith(alias.toLowerCase()) || !/^(\s|$)/.test(text.slice(alias.length))) continue;
    found = { agent, length: alias.length };
  }
  return found;
}

export function threadAgentLabel(agents: AgentChoice[] | undefined, thread: Thread, name = thread.agent) {
  // A read-only view must not infer a name from another person's job or its private fields.
  if (thread.run_agent || thread.mine === false) return thread.run_agent;
  return name ? agentLabel(agents, name) : undefined;
}

export function AgentField({ id, agents, value, defaultValue, onChange, disabled }: {
  id: string;
  agents?: AgentChoice[];
  value?: string;
  defaultValue?: string;
  onChange?: (value: string) => void;
  disabled?: boolean;
}) {
  const select = useRef<HTMLSelectElement>(null);
  const [choice, setChoice] = useState(defaultValue);
  const multiple = (agents?.length ?? 0) > 1;
  // A native form reset does not fire the select's change event.
  useEffect(() => {
    const form = select.current?.form;
    const reset = () => setChoice(defaultValue);
    form?.addEventListener('reset', reset);
    return () => form?.removeEventListener('reset', reset);
  }, [multiple, defaultValue]);
  if (!agents?.length) return null;
  if (agents.length === 1) return <p className="agent-single"><span className="agent-single-label">Assign to:</span> <AgentChip name={agents[0].label}/></p>;
  const selected = value ?? choice;
  const label = selected && agentLabel(agents, selected);
  const known = new Set(agents.map((agent) => agent.name));
  const unknown = [...new Set([value, defaultValue].filter((name): name is string => !!name && !known.has(name)))];
  return <><label htmlFor={id}>Assign to</label><span className="agent-picker">
    {label && <AgentChip name={label} avatarOnly/>}
    <Select listboxLabel="Assign to" ref={select} id={id} name="agent" disabled={disabled} aria-describedby={`${id}-hint`} value={value} defaultValue={value === undefined ? defaultValue ?? '' : undefined} onChange={(event) => { setChoice(event.target.value); onChange?.(event.target.value); }}>
      <option value="">Any agent</option>
      {unknown.map((name) => <option key={name} value={name}>{name}</option>)}
      {agents.map((agent) => <option key={agent.name} value={agent.name}>{`${agent.label}${agent.ready ? '' : ' (not ready)'}`}</option>)}
    </Select>
  </span><span className="muted" id={`${id}-hint`}>Choose who does the work, or let Factory pick an available agent.</span></>;
}

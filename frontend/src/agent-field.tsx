import { Select } from './select';
import { useEffect, useRef, useState } from 'react';
import { AgentChip, type Thread } from './thread-card';

// AgentChoice is one named agent the server lets a person pick. It has no models, keys, or Worker identity.
export type AgentChoice = { name: string; label: string; ready: boolean; service_label?: string };

export function threadAgentLabel(agents: AgentChoice[] | undefined, thread: Thread, name = thread.agent) {
  // Redacted rows (including operator rows without a title or mine flag) carry a label, not an ID. Never guess their agent.
  if (thread.mine === false || (!thread.title && !thread.mine)) return thread.agent;
  if (name) return agents?.find(agent => agent.name === name)?.label || name;
  return agents?.length === 1 ? agents[0].label : undefined;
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
  const label = agents.find(agent => agent.name === selected)?.label || selected;
  const known = new Set(agents.map((agent) => agent.name));
  const unknown = [...new Set([value, defaultValue].filter((name): name is string => !!name && !known.has(name)))];
  return <><label htmlFor={id}>Assign to</label><span className="agent-picker">
    {label && <AgentChip name={label} avatarOnly/>}
    <Select listboxLabel="Assign to" ref={select} id={id} name="agent" disabled={disabled} aria-describedby={`${id}-hint`} value={value} defaultValue={value === undefined ? defaultValue ?? '' : undefined} onChange={(event) => { setChoice(event.target.value); onChange?.(event.target.value); }}>
      <option value="">Any available agent</option>
      {unknown.map((name) => <option key={name} value={name}>{name}</option>)}
      {agents.map((agent) => <option key={agent.name} value={agent.name}>{`${agent.label}${agent.ready ? '' : ' (not ready)'}`}</option>)}
    </Select>
  </span><span className="muted" id={`${id}-hint`}>Choose who does the work, or let Factory pick an available agent.</span></>;
}

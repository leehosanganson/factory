// AgentChoice is one named agent the server lets a person pick. It has no models, keys, or Worker identity.
export type AgentChoice = { name: string; label: string; ready: boolean };

export function AgentField({ id, agents, value, defaultValue, onChange, disabled }: {
  id: string;
  agents?: AgentChoice[];
  value?: string;
  defaultValue?: string;
  onChange?: (value: string) => void;
  disabled?: boolean;
}) {
  if (!agents?.length) return null;
  if (agents.length === 1) return <p className="agent-single"><span className="agent-single-label">Assign to:</span> <span className="agent-chip">{agents[0].label}</span></p>;
  const known = new Set(agents.map((agent) => agent.name));
  const unknown = [...new Set([value, defaultValue].filter((name): name is string => !!name && !known.has(name)))];
  return <><label htmlFor={id}>Assign to</label><select id={id} name="agent" disabled={disabled} aria-describedby={`${id}-hint`} value={value} defaultValue={value === undefined ? defaultValue ?? '' : undefined} onChange={(event) => onChange?.(event.target.value)}>
    <option value="">Any available agent</option>
    {unknown.map((name) => <option key={name} value={name}>{name}</option>)}
    {agents.map((agent) => <option key={agent.name} value={agent.name}>{`${agent.label}${agent.ready ? '' : ' (not ready)'}`}</option>)}
  </select><span className="muted" id={`${id}-hint`}>Choose who does the work, or let Factory pick an available agent.</span></>;
}

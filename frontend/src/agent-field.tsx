// AgentChoice is one named agent the server lets a person pick. It has no models, keys, or Worker identity.
export type AgentChoice = { name: string; label: string; ready: boolean };

// AgentField lets a person choose which agent runs a request. It appears only when two or
// more agents are configured. Automatic leaves the choice to Factory's default order.
export function AgentField({ id, agents, value, defaultValue, onChange, disabled }: {
  id: string;
  agents?: AgentChoice[];
  value?: string;
  defaultValue?: string;
  onChange?: (value: string) => void;
  disabled?: boolean;
}) {
  if (!agents || agents.length < 2) return null;
  const known = new Set(agents.map((agent) => agent.name));
  const unknown = [...new Set([value, defaultValue].filter((name): name is string => !!name && !known.has(name)))];
  return <><label htmlFor={id}>Agent</label><select id={id} name="agent" disabled={disabled} aria-describedby={`${id}-hint`} value={value} defaultValue={value === undefined ? defaultValue ?? '' : undefined} onChange={(event) => onChange?.(event.target.value)}>
    <option value="">Automatic</option>
    {unknown.map((name) => <option key={name} value={name}>{name}</option>)}
    {agents.map((agent) => <option key={agent.name} value={agent.name}>{`${agent.label}${agent.ready ? '' : ' (not ready)'}`}</option>)}
  </select><span className="muted" id={`${id}-hint`}>Which AI assistant does the work. Automatic lets Factory choose.</span></>;
}

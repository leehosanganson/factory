import { createContext, useContext } from 'react';
import { faceInitials } from './face-initials';
import { hueStyle } from './project-look';
// AgentMarks holds the letters of every agent's mark by the name people read, so each place that shows an agent shows the same.
export const AgentMarks = createContext<ReadonlyMap<string, string>>(new Map());
// AgentNames holds the name people read by agent ID, because a saved ticket keeps only the ID.
export const AgentNames = createContext<ReadonlyMap<string, string>>(new Map());

// A control or caption that already names the face supplies its accessible text.
export function Face({ name: given, agent = false, className, captioned = false, initials }: {
  name: string; agent?: boolean; className?: string; captioned?: boolean; initials?: string;
}) {
  const marks = useContext(AgentMarks);
  const names = useContext(AgentNames);
  // A name someone chose wins over an ID that reads the same.
  const name = agent && !marks.has(given) ? names.get(given) ?? given : given;
  const letters = initials || (agent && marks.get(name)) || faceInitials(name, agent);
  return <span className={className ?? (agent ? 'ticket-face agent-face' : 'ticket-face')} data-face="" data-kind={agent ? 'agent' : 'person'}
    style={hueStyle(name)} data-wide={/[MW]/i.test(letters) || undefined}
    title={name} role={captioned ? undefined : 'img'} aria-hidden={captioned || undefined} aria-label={captioned ? undefined : name}>
    {letters}
  </span>;
}

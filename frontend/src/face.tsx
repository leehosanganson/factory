import { faceInitials } from './face-initials';
import { hueStyle } from './project-look';
import type { StatusKey } from './status';

export type Mood = 'idle' | 'working' | 'asking' | 'done' | 'stuck';
export function agentMood(state?: StatusKey): Mood {
  switch (state) {
    case 'working': return 'working';
    case 'needs_you': return 'asking';
    case 'done': case 'review': return 'done';
    case 'failed': case 'stopped': return 'stuck';
    default: return 'idle';
  }
}

// A control or caption that already names the face supplies its accessible text.
export function Face({ name, agent = false, mood = 'idle', className, captioned = false }: {
  name: string; agent?: boolean; mood?: Mood; className?: string; captioned?: boolean;
}) {
  const letters = faceInitials(name);
  return <span className={className ?? (agent ? 'ticket-face agent-face' : 'ticket-face')} data-face="" data-kind={agent ? 'agent' : 'person'}
    style={hueStyle(name)} data-mood={agent ? mood : undefined} data-wide={!agent && /[MW]/i.test(letters) || undefined}
    title={name} role={captioned ? undefined : 'img'} aria-hidden={captioned || undefined} aria-label={captioned ? undefined : name}>
    {agent ? <svg aria-hidden="true" viewBox="0 0 28 28" fill="none" stroke="white" strokeWidth="3" strokeLinecap="round">
      <path d={mood === 'stuck' ? 'M8 14l3 1m6 0 3-1' : mood === 'asking' ? 'M10 8v5m8-5v5' : mood === 'working' ? 'M11 12v3m8-3v3' : 'M10 11v3m8-3v3'}/>
      {mood === 'done' && <path d="M11 18q3 3 6 0" strokeWidth="1.6"/>}
    </svg> : letters}
  </span>;
}

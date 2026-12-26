import { faceInitials } from './face-initials';
import { hueStyle } from './project-look';
// A control or caption that already names the face supplies its accessible text.
export function Face({ name, agent = false, className, captioned = false }: {
  name: string; agent?: boolean; className?: string; captioned?: boolean;
}) {
  const letters = faceInitials(name);
  return <span className={className ?? (agent ? 'ticket-face agent-face' : 'ticket-face')} data-face="" data-kind={agent ? 'agent' : 'person'}
    style={hueStyle(name)} data-wide={/[MW]/i.test(letters) || undefined}
    title={name} role={captioned ? undefined : 'img'} aria-hidden={captioned || undefined} aria-label={captioned ? undefined : name}>
    {letters}
  </span>;
}

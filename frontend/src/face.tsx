import { faceInitials } from './face-initials';
import { Icon } from './icons';

// A control or caption that already names the face supplies its accessible text.
export function Face({ name, agent = false, className, captioned = false }: {
  name: string; agent?: boolean; className?: string; captioned?: boolean;
}) {
  const letters = faceInitials(name);
  return <span className={className ?? (agent ? 'ticket-face agent-face' : 'ticket-face')} data-kind={agent ? 'agent' : 'person'}
    data-wide={/[MW]/i.test(letters) || undefined} title={name} role={captioned ? undefined : 'img'} aria-hidden={captioned || undefined} aria-label={captioned ? undefined : name}>
    {agent && name === 'Any agent' ? <Icon name="assign"/> : letters}
  </span>;
}

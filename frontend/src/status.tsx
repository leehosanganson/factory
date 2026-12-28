import { Icon } from './icons';
import { statuses, type Status, type StatusKey } from './ticket-status';

export * from './ticket-status';

export function StateMark({ state, still }: { state: StatusKey; still?: boolean }) {
  if (state === 'needs_you') return <svg aria-hidden="true" className="state-needs_you" width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeLinecap="round" strokeLinejoin="round" strokeWidth="2">
    <path d="M4 21l1-5a9 9 0 1 1 4 4ZM10 9a2.2 2.2 0 1 1 3 2l-1 1v.5M12 16h.1"/>
  </svg>;
  return <Icon name={statuses[state].icon} className={`state-${state}${still ? ' is-still' : ''}`}/>;
}

// StatusChip is the one status chip: the status word, coloured by its tone. The icon stands in lane headings only.
export function StatusChip({ status, className, title, as: Tag = 'span' }: { status: Status; className?: string; title?: string; as?: 'span' | 'p' }) {
  return <Tag className={'status-chip' + (className ? ' ' + className : '')} data-status={status.key} data-tone={status.tone} title={title}>
    {status.word}
  </Tag>;
}

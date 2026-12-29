import { useRef } from 'react';
import { IconButton } from './icons';
import { useProjectOptions } from './repository-field';
import { Select } from './select';
import { ticketRequestKey, type FailedTicket, type QuickTicket } from './quick-tickets';

// QuickAdd is the title field at the top of Todo: Enter adds a plain ticket and leaves the field ready for the next
// one. The typed text and project live in quick-tickets.ts, so closing the field or leaving the board keeps them.
export function QuickAdd({ repositories, repository, onRepository, text, onText, onAdd, onClose }: {
  repositories: string[];
  repository: string;
  onRepository: (repository: string) => void;
  text: string;
  onText: (text: string) => void;
  onAdd: (ticket: QuickTicket) => void;
  onClose: () => void;
}) {
  const { options, remember } = useProjectOptions(repositories);
  const missing = !repositories.includes(repository);
  const field = useRef<HTMLInputElement>(null);
  return <form className="quick-add" aria-label="Add to Todo" onSubmit={(event) => {
    event.preventDefault();
    const task = text.trim();
    if (!task || missing) return;
    const key = ticketRequestKey();
    onText('');
    field.current?.focus();
    onAdd({ repository, task, key });
  }} onKeyDown={(event) => {
    if (event.key !== 'Escape' || event.defaultPrevented || event.nativeEvent.isComposing) return;
    event.preventDefault();
    onClose();
  }}>
    <input ref={field} type="text" aria-label="Title" placeholder="Title" maxLength={500} autoComplete="off" enterKeyHint="done" value={text} onChange={(event) => onText(event.target.value)}/>
    {(missing || repositories.length > 1) && <Select searchable projects id="quick-add-project" listboxLabel="Project" aria-label="Project" value={missing ? '' : repository} onChange={(event) => { remember(event.currentTarget.value); onRepository(event.currentTarget.value); }}>
      {missing && <option value="" disabled>Choose project</option>}
      {options}
    </Select>}
    <button type="submit" disabled={missing || !text.trim()}>Add</button>
  </form>;
}

// FailedTickets are the tickets the server refused. They stay at the top of Todo, whether or not the field is open,
// until a retry adds them or the person discards them.
export function FailedTickets({ tickets, onRetry, onDiscard }: { tickets: FailedTicket[]; onRetry: (ticket: QuickTicket) => void; onDiscard: (key: string) => void }) {
  if (!tickets.length) return null;
  return <ul className="failed-tickets" aria-label="Tickets not added">
    {tickets.map((ticket) => <li key={ticket.key}>
      <p>{ticket.task}</p>
      <p className="draft-error" data-message="error">{ticket.message}</p>
      <button type="button" className="secondary" aria-busy={ticket.retrying} aria-disabled={ticket.retrying} onClick={() => onRetry(ticket)}>Retry</button>
      <IconButton icon="trash" label="Discard" disabled={ticket.retrying} onClick={() => onDiscard(ticket.key)}/>
    </li>)}
  </ul>;
}

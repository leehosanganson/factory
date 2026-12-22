import { useContext, useRef } from 'react';
import { IconButton } from './icons';
import { FolderProjectsContext, repositoryLabel } from './repository-field';
import { Select } from './select';
import type { TicketRequest } from './request-composer';

// QuickTicket is a ticket sent from the title field. A retry keeps its key, so the server never adds it twice.
export type QuickTicket = TicketRequest & { key: string };
export type FailedTicket = QuickTicket & { message: string };

// QuickAdd is the title field at the top of Todo: Enter adds a plain ticket and leaves the field ready for the next
// one. The typed text and project live with the board, so closing the field keeps them.
export function QuickAdd({ repositories, repository, onRepository, text, onText, onAdd, onClose }: {
  repositories: string[];
  repository: string;
  onRepository: (repository: string) => void;
  text: string;
  onText: (text: string) => void;
  onAdd: (ticket: QuickTicket) => void;
  onClose: () => void;
}) {
  const folders = useContext(FolderProjectsContext);
  const field = useRef<HTMLInputElement>(null);
  return <form className="quick-add" aria-label="Add to Todo" onSubmit={(event) => {
    event.preventDefault();
    const task = text.trim();
    if (!task) return;
    onText('');
    field.current?.focus();
    onAdd({ repository, task, key: crypto.randomUUID() });
  }} onKeyDown={(event) => {
    if (event.key !== 'Escape' || event.defaultPrevented || event.nativeEvent.isComposing) return;
    event.preventDefault();
    onClose();
  }}>
    <input ref={field} type="text" autoFocus aria-label="Title" placeholder="Title" maxLength={500} autoComplete="off" enterKeyHint="done" value={text} onChange={(event) => onText(event.target.value)}/>
    {repositories.length > 1 && <Select id="quick-add-project" listboxLabel="Project" aria-label="Project" value={repository} onChange={(event) => onRepository(event.currentTarget.value)}>
      {repositories.map((name) => <option key={name} value={name}>{repositoryLabel(name, folders)}</option>)}
    </Select>}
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
      <button type="button" className="secondary" onClick={() => onRetry(ticket)}>Retry</button>
      <IconButton icon="trash" label="Discard" onClick={() => onDiscard(ticket.key)}/>
    </li>)}
  </ul>;
}

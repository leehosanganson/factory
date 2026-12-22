import { useContext, useRef, useState } from 'react';
import { announce } from './announcer';
import { FolderProjectsContext, repositoryLabel } from './repository-field';
import { Select } from './select';
import type { TicketRequest } from './request-composer';

type Entry = TicketRequest & { key: string };

// QuickAdd is the title field at the top of Todo: Enter adds a plain ticket and leaves the field ready for the next
// one. A ticket the server refuses stays under the field with Retry, so nothing typed is lost.
export function QuickAdd({ repositories, usual, text, onText, onAdd, onClose }: {
  repositories: string[];
  // usual is the project offered first when there are several.
  usual?: string;
  // The typed text lives with the board, so closing the field keeps it.
  text: string;
  onText: (text: string) => void;
  onAdd: (ticket: TicketRequest, key: string) => Promise<void>;
  onClose: () => void;
}) {
  const folders = useContext(FolderProjectsContext);
  const field = useRef<HTMLInputElement>(null);
  const [repository, setRepository] = useState(usual && repositories.includes(usual) ? usual : repositories[0]);
  const [failed, setFailed] = useState<(Entry & { message: string })[]>([]);

  async function add(entry: Entry) {
    setFailed((rows) => rows.filter((row) => row.key !== entry.key));
    try {
      await onAdd({ repository: entry.repository, task: entry.task }, entry.key);
    } catch (error) {
      const message = (error as Error).message;
      setFailed((rows) => [...rows, { ...entry, message }]);
      announce(`Not added: ${entry.task}. ${message}`, 'assertive');
    }
  }
  return <form className="quick-add" aria-label="Add to Todo" onSubmit={(event) => {
    event.preventDefault();
    const task = text.trim();
    if (!task) return;
    onText('');
    field.current?.focus();
    void add({ repository, task, key: crypto.randomUUID() });
  }} onKeyDown={(event) => {
    if (event.key !== 'Escape' || event.defaultPrevented || event.nativeEvent.isComposing) return;
    event.preventDefault();
    onClose();
  }}>
    <input ref={field} type="text" autoFocus aria-label="Title" placeholder="Title" maxLength={500} autoComplete="off" enterKeyHint="done" value={text} onChange={(event) => onText(event.target.value)}/>
    {repositories.length > 1 && <Select id="quick-add-project" listboxLabel="Project" aria-label="Project" value={repository} onChange={(event) => setRepository(event.currentTarget.value)}>
      {repositories.map((name) => <option key={name} value={name}>{repositoryLabel(name, folders)}</option>)}
    </Select>}
    {failed.map((row) => <p key={row.key} className="draft-error" data-message="error">{row.task}: {row.message} <button type="button" className="secondary" onClick={() => {
      field.current?.focus();
      void add(row);
    }}>Retry</button></p>)}
  </form>;
}

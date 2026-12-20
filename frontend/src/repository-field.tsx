import { Select } from './select';
import { createContext, useContext, type ChangeEvent } from 'react';

// FolderProjectsContext lists the project names that come from the projects folder,
// so the picker can label them. It is empty when the Controller lists none.
export const FolderProjectsContext = createContext<string[]>([]);

// repositoryLabel shows the empty practice project in plain words; its alias stays "local".
// A project from the projects folder says so, and shows only its name.
export function repositoryLabel(name: string, folders: string[] = []): string {
  if (name === 'local') return 'Practice project (empty)';
  return folders.includes(name) ? `${name} (projects folder)` : name;
}

// RepositoryField lets people pick a repository by name. When the server lists
// none (older servers), it falls back to a text box for the repository alias.
export function RepositoryField({ id, label, listbox, repositories, value, defaultValue, onChange, disabled }: {
  id: string;
  listbox?: boolean;
  label: string;
  repositories?: string[];
  value?: string;
  defaultValue?: string;
  onChange?: (value: string) => void;
  disabled?: boolean;
}) {
  const folders = useContext(FolderProjectsContext);
  const change = (event: ChangeEvent<HTMLInputElement | HTMLSelectElement>) => onChange?.(event.target.value);
  const only = repositories?.length === 1 ? repositories[0] : undefined;
  if (!repositories?.length) {
    return <><label htmlFor={id}>{label}</label><input id={id} name="repository" disabled={disabled} maxLength={64} required autoComplete="off" value={value} defaultValue={defaultValue} onChange={change} aria-describedby={`${id}-help`}/><p id={`${id}-help`} className="muted">The folder of code Factory works on.</p></>;
  }
  const options = value && !repositories.includes(value) ? [value, ...repositories] : defaultValue && !repositories.includes(defaultValue) ? [defaultValue, ...repositories] : repositories;
  return <><label htmlFor={id}>{label}</label><Select listboxLabel={listbox ? label : undefined} id={id} name="repository" disabled={disabled} required value={value} defaultValue={value === undefined ? defaultValue || only || '' : undefined} onChange={change}>
    {!only && <option value="" disabled>Choose a project</option>}
    {options.map((name) => <option key={name} value={name}>{repositoryLabel(name, folders)}</option>)}
  </Select></>;
}

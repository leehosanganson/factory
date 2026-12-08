import type { ChangeEvent } from 'react';

// RepositoryField lets people pick a repository by name. When the server lists
// none (older servers), it falls back to a text box for the repository alias.
export function RepositoryField({ id, label, repositories, value, defaultValue, onChange }: {
  id: string;
  label: string;
  repositories?: string[];
  value?: string;
  defaultValue?: string;
  onChange?: (value: string) => void;
}) {
  const change = (event: ChangeEvent<HTMLInputElement | HTMLSelectElement>) => onChange?.(event.target.value);
  const only = repositories?.length === 1 ? repositories[0] : undefined;
  if (!repositories?.length) {
    return <><label htmlFor={id}>{label}</label><input id={id} name="repository" maxLength={64} required autoComplete="off" value={value} defaultValue={defaultValue} onChange={change} aria-describedby={`${id}-help`}/><p id={`${id}-help`} className="muted">The folder of code Factory works on.</p></>;
  }
  const options = value && !repositories.includes(value) ? [value, ...repositories] : defaultValue && !repositories.includes(defaultValue) ? [defaultValue, ...repositories] : repositories;
  return <><label htmlFor={id}>{label}</label><select id={id} name="repository" required value={value} defaultValue={value === undefined ? defaultValue || only || '' : undefined} onChange={change} aria-describedby={`${id}-help`}>
    {!only && <option value="" disabled>Choose a project</option>}
    {options.map((name) => <option key={name} value={name}>{name}</option>)}
  </select><p id={`${id}-help`} className="muted">The folder of code Factory works on.</p></>;
}

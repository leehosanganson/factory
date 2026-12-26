import { Select } from './select';
import { createContext, useContext, type ChangeEvent } from 'react';
import { useFolderLabel } from './folder-names';

export const ProjectUser = createContext<string | undefined>(undefined);

const recentKey = (user?: string) => user && 'factory.projects.recent.' + user;
// recentFolders are the folders this person used on this device, the last one first.
export function recentFolders(user?: string): string[] {
  const key = recentKey(user);
  try { return key && localStorage.getItem(key)?.split(',') || []; } catch { return []; /* Storage is optional. */ }
}

// useRecentFolders reads them, and remembers one more.
export function useRecentFolders() {
  const user = useContext(ProjectUser);
  const key = recentKey(user);
  const recent = recentFolders(user);
  function remember(name: string) {
    try {
      if (key) localStorage.setItem(key, [name, ...recent.filter(item => item !== name)].slice(0, 50).join(','));
    } catch { /* Keep the server order. */ }
  }
  return { recent, remember };
}

export function useProjectOptions(repositories: string[]) {
  const label = useFolderLabel();
  const { recent: used, remember } = useRecentFolders();
  const recent = used.slice(0, 5);
  const rank = (name: string) => recent.includes(name) ? recent.indexOf(name) : recent.length;
  // The folders of one project stand together, after the recent ones and before those that stand alone. While there are
  // no projects the order is the server's.
  const labels = repositories.map(label);
  const sorted = labels.some(({ project }) => project);
  labels.sort((a, b) => rank(a.alias) - rank(b.alias) || Number(!a.project) - Number(!b.project) || (sorted ? a.text.localeCompare(b.text, undefined, { numeric: true }) : 0));
  const options = labels.map(({ alias, text }) => <option key={alias} value={alias}>{text}</option>);
  function look(alias: string) {
    if (!alias) return;
    const folder = label(alias);
    const { id, name, picture } = folder.project ?? { id: alias, name: folder.text, picture: '' };
    return { label: folder, mark: { id, name, picture } };
  }
  return { options, remember, look };
}

// RepositoryField lets people pick a repository by name. When the server lists
// none (older servers), it falls back to a text box for the repository alias.
export function RepositoryField({ id, label, repositories, value, defaultValue, onChange, disabled, hideLabel }: {
  id: string;
  label: string;
  repositories?: string[];
  value?: string;
  defaultValue?: string;
  onChange?: (value: string) => void;
  disabled?: boolean;
  // hideLabel keeps the label for screen readers only, where the picker's own words say what it is.
  hideLabel?: boolean;
}) {
  const extra = value || defaultValue;
  const names = repositories ?? [];
  const { options, remember, look } = useProjectOptions(extra && !names.includes(extra) ? [extra, ...names] : names);
  const change = (event: ChangeEvent<HTMLInputElement | HTMLSelectElement>) => {
    if (names.length) remember(event.target.value);
    onChange?.(event.target.value);
  };
  const only = repositories?.length === 1 ? repositories[0] : undefined;
  if (!repositories?.length) {
    return <><label htmlFor={id}>{label}</label><input id={id} name="repository" disabled={disabled} maxLength={64} required autoComplete="off" value={value} defaultValue={defaultValue} onChange={change} aria-describedby={`${id}-help`}/><p id={`${id}-help`} className="muted">The folder of code Factory works on.</p></>;
  }
  return <><label htmlFor={id} className={hideLabel ? 'sr-only' : undefined}>{label}</label><Select searchable projects look={hideLabel ? look : undefined} listboxLabel={label} id={id} name="repository" disabled={disabled} required value={value} defaultValue={value === undefined ? defaultValue || only || '' : undefined} onChange={change}>
    {!only && <option value="" disabled>Choose a project</option>}
    {options}
  </Select></>;
}

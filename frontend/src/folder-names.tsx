import { createContext, useContext } from 'react';
import type { StoredProject } from './project-groups';
import './folder-names.css';

// Folder projects still use a different result destination.
export const FolderProjectsContext = createContext<string[]>([]);

// repositoryLabel shows the empty practice project in plain words; its alias stays "local".
export function repositoryLabel(name: string, folders: string[] = []): string {
  if (name === 'local' && !folders.includes(name)) return 'Practice project (empty)';
  return name;
}

// FolderLabel is how a list names a folder: text in one line, and its parts when it is in a project this person sees.
export type FolderLabel = { alias: string; text: string; folder: string; project?: StoredProject };

// nameFolders makes the one label every list uses: "Project / Folder", or one name for a folder that stands alone or is
// called like its project. A folder in a project this person cannot see is not in projects, so it reads like any other
// that stands alone. Folders that would read the same show their alias too. While there are no projects a folder keeps
// the name it has in each list.
export function nameFolders(projects: StoredProject[], aliases: string[], titleOf: (alias: string) => string) {
  const homes = new Map(projects.flatMap(project => project.folders.map(alias => [alias, project] as const)));
  const key = (alias: string) => {
    const project = homes.get(alias)?.name;
    const title = titleOf(alias);
    return `${project === title ? '' : project ?? ''}\n${title}`;
  };
  const seen = new Map<string, number>();
  for (const alias of new Set([...aliases, ...homes.keys()])) seen.set(key(alias), (seen.get(key(alias)) ?? 0) + 1);
  return (alias: string, alone = alias): FolderLabel => {
    const project = homes.get(alias);
    const known = titleOf(alias);
    const title = projects.length > 0 && known !== alias ? known : alone;
    const folder = projects.length > 0 && title !== alias && seen.get(key(alias))! > 1 ? `${title} (${alias})` : title;
    return { alias, folder, text: project && project.name !== folder ? `${project.name} / ${folder}` : folder, project };
  };
}

export const FolderNames = createContext(nameFolders([], [], alias => alias));

export function useFolderLabel() {
  const name = useContext(FolderNames);
  const folders = useContext(FolderProjectsContext);
  return (alias: string) => name(alias, repositoryLabel(alias, folders));
}

// FolderName draws a label on one line. Where there is little room the project is cut first, never the folder.
export function FolderName({ label: { text, folder, project } }: { label: FolderLabel }) {
  if (!project || text === folder) return folder;
  return <span className="folder-name" title={text}><span className="folder-name-project">{project.name}</span><span className="folder-name-folder"> / {folder}</span></span>;
}

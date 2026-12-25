import { useEffect, useState } from 'react';
import { FirstRunCard } from './first-run-card';
import { loadNotebooks, type NotebookSummary } from './notebook-api';

// The server lists notebook folders in repositories too, so a name is a project only if it is not a notebook.
// A repository that is not a folder project is a GitHub or link project, which is never a notebook: no list call is needed.
export function hasLinkedProject(repositories: string[], folders: string[]): boolean {
  return repositories.some((name) => name !== 'local' && !folders.includes(name));
}

// hasCodeProject says whether any project other than the empty practice project and the notebooks is set up.
export function hasCodeProject(repositories: string[], notebooks: NotebookSummary[]): boolean {
  const notebookNames = new Set(notebooks.map((notebook) => notebook.name));
  return repositories.some((name) => name !== 'local' && !notebookNames.has(name));
}

// NotebookList is undefined while the list is loading, and null when it could not be read.
export type NotebookList = NotebookSummary[] | null | undefined;

// useNotebookList reads the notebooks when they are wanted.
export function useNotebookList(wanted: boolean): NotebookList {
  const [notebooks, setNotebooks] = useState<NotebookList>();
  useEffect(() => {
    if (!wanted) return;
    let active = true;
    loadNotebooks()
      .then((value) => { if (active) setNotebooks(value); })
      .catch(() => { if (active) setNotebooks(null); });
    return () => { active = false; };
  }, [wanted]);
  return notebooks;
}

// StartChoice offers the two places for work. When notebooks cannot be read, it offers only the ways to add a project.
export function StartChoice({ notebooks }: { notebooks: NotebookList }) {
  if (notebooks === undefined) return null;
  if (notebooks === null) return <FirstRunCard/>;
  return <section className="start-choice" aria-label="Start here">
    <a className="start-choice-card" href="#everything?kind=notebook&new=notebook">New notebook</a>
    <a className="start-choice-card" href="#add-project">Add a project</a>
  </section>;
}

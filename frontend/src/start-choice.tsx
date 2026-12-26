import { useEffect, useState } from 'react';
import { FirstRunCard } from './first-run-card';
import { loadNotebooks, type NotebookSummary } from './notebook-api';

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

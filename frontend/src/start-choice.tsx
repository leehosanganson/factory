import type { ReactNode } from 'react';
import { useEffect, useState } from 'react';
import { loadNotebooks, type NotebookSummary } from './notebook-api';
import { notebookHref } from './notebook-links';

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

// Enough to pick up recent writing without pushing the board off the screen; All notebooks has the rest.
const shownNotebooks = 5;

// StartChoice shows on the Requests page to an operator with no projects. With no notebooks either, it offers
// the two ways to begin as cards. With notebooks but no projects, it lists the notebooks. Teammates never see it.
// When it offers neither, the fallback (the software setup block) is shown instead, so the two never appear together.
export function StartChoice({ repositories, folders, fallback = null }: { repositories: string[]; folders: string[]; fallback?: ReactNode }) {
  const linked = hasLinkedProject(repositories, folders);
  // undefined is still loading, so nothing is drawn yet; null means the notebook list could not be read.
  const [notebooks, setNotebooks] = useState<NotebookSummary[] | null>();
  useEffect(() => {
    if (linked) return;
    let active = true;
    loadNotebooks()
      .then((value) => { if (active) setNotebooks(value); })
      .catch(() => { if (active) setNotebooks(null); });
    return () => { active = false; };
  }, [linked]);
  if (linked) return <>{fallback}</>;
  if (notebooks === undefined) return null;
  if (notebooks === null) return <>{fallback}</>;
  if (hasCodeProject(repositories, notebooks)) return <>{fallback}</>;
  if (notebooks.length > 0) {
    return <section className="panel start-choice" aria-labelledby="your-notebooks-title">
      <h2 id="your-notebooks-title">Your notebooks</h2>
      <ul className="notebook-list" aria-label="Your notebooks">
        {notebooks.slice(0, shownNotebooks).map((notebook) => <li key={notebook.name}><a className="notebook-link" href={notebookHref(notebook.name)}>{notebook.title || notebook.name}</a></li>)}
      </ul>
      <div className="actions">
        <a className="secondary" href="#notebooks">All notebooks</a>
        <a className="secondary" href="#notebooks/new">New notebook</a>
      </div>
    </section>;
  }
  return <section className="start-choice" aria-label="Start here">
    <div className="start-choice-cards">
      <a className="start-choice-card" href="#notebooks/new">New notebook</a>
      <a className="start-choice-card" href="#add-project">Add a project</a>
    </div>
  </section>;
}

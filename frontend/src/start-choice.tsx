import { useEffect, useState } from 'react';
import { loadNotebooks, notebookHref, type NotebookSummary } from './notebooks';

// StartChoice shows on the Requests page to an operator with no projects. With no notebooks either, it offers
// the two ways to begin. With notebooks but no projects, it lists the notebooks. Teammates never see it.
export function StartChoice({ repositories, folders }: { repositories: string[]; folders: string[] }) {
  // undefined is still loading; null means the notebook list could not be read, so nothing is shown.
  const [notebooks, setNotebooks] = useState<NotebookSummary[] | null>();
  useEffect(() => {
    let active = true;
    loadNotebooks()
      .then((value) => { if (active) setNotebooks(value); })
      .catch(() => { if (active) setNotebooks(null); });
    return () => { active = false; };
  }, []);
  if (!notebooks) return null;
  const notebookNames = new Set(notebooks.map((notebook) => notebook.name));
  // Notebooks are folders in the projects folder, so they are left out when counting projects.
  const hasProjects = repositories.some((name) => name !== 'local') || folders.some((name) => !notebookNames.has(name));
  if (hasProjects) return null;
  if (notebooks.length > 0) {
    return <section className="panel start-choice" aria-labelledby="your-notebooks-title">
      <p className="eyebrow">Notebooks</p>
      <h2 id="your-notebooks-title">Your notebooks</h2>
      <ul className="notebook-list" aria-label="Your notebooks">
        {notebooks.map((notebook) => <li key={notebook.name}><a className="notebook-link" href={notebookHref(notebook.name)}>{notebook.title || notebook.name}</a></li>)}
      </ul>
      <div className="actions">
        <a className="secondary" href="#notebooks">All notebooks</a>
        <a className="secondary" href="#notebooks/new">New notebook</a>
      </div>
    </section>;
  }
  return <section className="panel start-choice" aria-labelledby="start-choice-title">
    <p className="eyebrow">Start here</p>
    <h2 id="start-choice-title">What would you like to work on?</h2>
    <p className="muted">Pick one to begin. You can use both later.</p>
    <div className="actions">
      <a href="#notebooks/new">Write and organise with AI help (Notebooks)</a>
      <a className="secondary" href="#add-project">Change a software project</a>
    </div>
  </section>;
}

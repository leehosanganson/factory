import type { ReactNode } from 'react';
import { useEffect, useState } from 'react';
import { loadNotebooks, notebookHref, type NotebookSummary } from './notebooks';

// StartChoice shows on the Requests page to an operator with no projects. With no notebooks either, it offers
// the two ways to begin as cards. With notebooks but no projects, it lists the notebooks. Teammates never see it.
// When it offers neither, the fallback (the software setup block) is shown instead, so the two never appear together.
export function StartChoice({ repositories, folders, fallback = null }: { repositories: string[]; folders: string[]; fallback?: ReactNode }) {
  // The server lists notebook folders in repositories too, so a name is a project only if it is not a notebook.
  // A repository that is not a folder project is a GitHub or link project, which is never a notebook: skip the list call.
  const hasLinkedProject = repositories.some((name) => name !== 'local' && !folders.includes(name));
  // undefined is still loading, so nothing is drawn yet; null means the notebook list could not be read.
  const [notebooks, setNotebooks] = useState<NotebookSummary[] | null>();
  useEffect(() => {
    if (hasLinkedProject) return;
    let active = true;
    loadNotebooks()
      .then((value) => { if (active) setNotebooks(value); })
      .catch(() => { if (active) setNotebooks(null); });
    return () => { active = false; };
  }, [hasLinkedProject]);
  if (hasLinkedProject) return <>{fallback}</>;
  if (notebooks === undefined) return null;
  if (notebooks === null) return <>{fallback}</>;
  const notebookNames = new Set(notebooks.map((notebook) => notebook.name));
  const hasProjects = repositories.some((name) => name !== 'local' && !notebookNames.has(name));
  if (hasProjects) return <>{fallback}</>;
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
    <div className="start-choice-cards">
      <a className="start-choice-card" href="#notebooks/new">
        <span className="start-choice-title">Write and organise with AI help (Notebooks)</span>
        <span className="start-choice-text">Plan, write and research. Hand pages to AI helpers.</span>
      </a>
      <a className="start-choice-card" href="#add-project">
        <span className="start-choice-title">Change a software project</span>
        <span className="start-choice-text">Fix or change a website or app&apos;s code.</span>
      </a>
    </div>
  </section>;
}

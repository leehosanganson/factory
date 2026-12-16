import { gitLabSetup, useChangeRequest } from './change-request';
import { Icon } from './icons';
import { promiseSteps } from './promise';

export function PromiseSteps() {
  return <ol className="promise-steps">
    {promiseSteps.map(({ title, icon, text }) => <li key={title}>
      <strong><Icon name={icon} />{title}</strong>
      <span>{text}</span>
    </li>)}
  </ol>;
}

export function EmptyRequests({ onNewRequest }: { onNewRequest: () => void }) {
  return <div className="empty-requests">
    <PromiseSteps />
    <button type="button" aria-haspopup="dialog" onClick={onNewRequest}>New request</button>
  </div>;
}

// FirstRunCard shows on the Requests page while only the empty practice
// project exists. It points the operator at the two ways to bring their own code. quiet makes every link secondary,
// so a stronger offer above it keeps the one filled button.
export function FirstRunCard({ quiet = false }: { quiet?: boolean }) {
  const cr = useChangeRequest();
  return <section className="panel first-run" aria-labelledby="first-run-title">
    <p className="eyebrow">Start here</p>
    <h2 id="first-run-title">Work on your own website</h2>
    <p className="muted">Factory has only an empty practice project for now. To work on your own code, connect it first.</p>
    <div className="actions">
      <a className={quiet ? 'secondary' : undefined} href="#settings/code">Paste a link to a public code project</a>
      {!cr.gitlab && <a className="secondary" href="#github">Connect GitHub</a>}
      <a className="secondary" href="#settings/code">Use a folder in your projects folder</a>
    </div>
    <p className="muted">A public link works for code on GitLab or another host, and finished work comes back as a download. {cr.gitlab ? gitLabSetup : 'Connect GitHub for private projects and pull requests (proposed changes for review).'} A folder in your projects folder keeps each result as a separate saved copy (a branch) that you can apply or undo.</p>
  </section>;
}

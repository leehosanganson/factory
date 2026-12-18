import { useChangeRequest } from './change-request';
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

// Fallback when the notebook list could not load.
export function FirstRunCard() {
  const cr = useChangeRequest();
  return <section className="start-choice" aria-label="Work on your own website">
    <div className="start-choice-cards">
      <a className="start-choice-card" href="#settings/code"><Icon name="code"/>Add a project</a>
      {!cr.gitlab && <a className="start-choice-card" href="#github"><Icon name="external"/>Connect GitHub</a>}
    </div>
  </section>;
}

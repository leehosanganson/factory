import { useChangeRequest } from './change-request';
import { Icon } from './icons';
import { statuses } from './status';

const path = [statuses.todo, statuses.working, statuses.review, statuses.done];

// An empty board shows the way a request goes, in the lanes' own marks and words, over the one button that starts it.
export function EmptyRequests({ onNewRequest }: { onNewRequest: () => void }) {
  return <section className="empty-requests" aria-label="No requests yet">
    <ol className="request-path">
      {path.map(({ word, icon, tone }) => <li key={word}><span className="row-mark" data-tone={tone}><Icon name={icon}/></span>{word}</li>)}
    </ol>
    <button type="button" aria-haspopup="dialog" onClick={onNewRequest}>New request</button>
  </section>;
}

// Fallback when the notebook list could not load.
export function FirstRunCard() {
  const cr = useChangeRequest();
  return <section className="start-choice" aria-label="Work on your own website">
    <a className="start-choice-card" href="#settings/code">Add a project</a>
    {!cr.gitlab && <a className="start-choice-card" href="#github">Connect GitHub</a>}
  </section>;
}

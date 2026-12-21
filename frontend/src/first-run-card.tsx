import { useChangeRequest } from './change-request';
import { Icon } from './icons';
import { factoryPromise } from './promise';

// An empty board states Factory's promise once, in place of the cards, with the primary way to start and one hint
// about who does the work.
export function EmptyRequests({ onNewRequest }: { onNewRequest: () => void }) {
  return <section className="empty-requests" aria-labelledby="empty-requests-title">
    <span className="empty-requests-icon" aria-hidden="true"><Icon name="assign"/></span>
    <h2 id="empty-requests-title">No requests yet</h2>
    <p>{factoryPromise}</p>
    <button type="button" aria-haspopup="dialog" onClick={onNewRequest}><Icon name="plus"/>New request</button>
    <p className="empty-requests-hint">Assign it to an agent to start the work, or to a person to keep it as a ticket.</p>
  </section>;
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

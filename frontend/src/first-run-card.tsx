import { useChangeRequest } from './change-request';
import { TicketExamples } from './first-request';
import { StateMark, statuses, type StatusKey } from './status';

const path: StatusKey[] = ['todo', 'working', 'needs_you', 'review', 'done'];

export function EmptyRequests({ onNewRequest, searching }: { onNewRequest: () => void; searching: boolean }) {
  const start = <button type="button" aria-haspopup="dialog" onClick={onNewRequest}>New ticket</button>;
  if (searching) return <div className="empty-requests">{start}</div>;
  return <section className="empty-requests" aria-label="No tickets yet">
    <h2>Your first ticket</h2>
    <ol className="request-path">
      {path.map(state => <li key={state}><span className="row-mark" data-tone={statuses[state].tone}><StateMark state={state}/></span>{statuses[state].word}</li>)}
    </ol>
    {start}
    <TicketExamples open={onNewRequest}/>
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

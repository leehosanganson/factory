import { useChangeRequest } from './change-request';
import { TicketExamples } from './first-request';
import { ProjectCover } from './project-look';
import { StateMark, statuses, type StatusKey } from './status';

const path: StatusKey[] = ['todo', 'working', 'review', 'done'];

// An empty board shows the way a request goes, in the lanes' own marks and words, over the one button that starts it.
export function EmptyRequests({ onNewRequest }: { onNewRequest: () => void }) {
  return <section className="empty-requests" aria-label="No tickets yet">
    <ProjectCover id="board"/>
    <h2>Your first ticket</h2>
    <ol className="request-path">
      {path.map(state => <li key={state}><span className="row-mark" data-tone={statuses[state].tone}><StateMark state={state}/></span>{statuses[state].word}</li>)}
    </ol>
    <button type="button" aria-haspopup="dialog" onClick={onNewRequest}>New ticket</button>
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

import { useContext, useEffect, useState } from 'react';
import { api } from './api';
import { useAnnounce } from './announcer';
import { FolderNames } from './folder-names';
import { ListError, LoadingRows } from './page';
import { answerPending, requestStatus, StatusChip } from './status';
import { threadLabel, type Thread } from './thread-card';

const groups = [
  ['working', 'Working on'], ['next', 'Up next'],
  ['waiting', 'Waiting for approval or an answer'], ['finished', 'Finished lately'],
] as const;

type Work = { user: { kind: 'person' | 'agent'; id: string; name: string; role?: string; me: boolean } } &
  Record<typeof groups[number][0], { tickets: Thread[]; more: boolean }>;

export const gone = 'This user is not here any more.';

// The board's live reads invalidate the groups, but its loaded pages may not include all this user's tickets.
export function useUserWork(kind: 'person' | 'agent', id: string, threads: Thread[]) {
  const [work, setWork] = useState<Work>();
  const [error, setError] = useState('');
  const [attempt, reload] = useState(0);
  useAnnounce(error, 'assertive');
  useAnnounce(id && !work && !error && 'Loading tickets.', 'polite', 1000);
  useEffect(() => {
    if (!id) return;
    const controller = new AbortController();
    const { signal } = controller;
    api<Work>(`/v1/users/${kind}/${encodeURIComponent(id)}/work`, { signal }).then(value => {
      if (!signal.aborted) { setWork(value); setError(''); }
    }, cause => {
      if (signal.aborted) return;
      setWork(undefined);
      setError(cause.status === 404 ? gone : 'Could not load tickets.');
    });
    return () => controller.abort();
  }, [kind, id, threads, attempt]);
  const content = work ? <WorkGroups work={work}/> : error === gone ? <p className="empty">{gone}</p> : error ?
    <ListError message={error} retry={() => { setError(''); reload(attempt + 1); }}/> : <LoadingRows/>;
  return { work, content, missing: error === gone };
}

// "Needs you" speaks to the reader, so another user's page names what the ticket needs.
function statusHere(ticket: Thread, mine: boolean) {
  const status = requestStatus(ticket);
  if (mine || status.key !== 'needs_you') return status;
  return { ...status, word: answerPending(ticket) ? 'Needs an answer' : 'Needs a decision' };
}

function WorkGroups({ work }: { work: Work }) {
  const folder = useContext(FolderNames);
  if (!groups.some(([key]) => work[key].tickets.length)) return <p className="muted">No tickets yet.</p>;
  return <div className="user-work">
    {groups.map(([key, title]) => {
      const { tickets, more } = work[key];
      if (!tickets.length) return null;
      return <section key={key} aria-labelledby={'work-' + key}>
        <h3 id={'work-' + key}>{title}</h3>
        {tickets.map(ticket => {
          const date = key === 'finished' && (ticket.completed_at || ticket.updated_at);
          return <a className="agent-work" key={ticket.id} href={'#request/' + encodeURIComponent(ticket.id)}>
            <small>{ticket.asset_id || ticket.id.replace(/^ticket-(\d+)$/, '#$1')}</small>
            <span>{threadLabel(ticket)}</span>
            <small>{ticket.project && folder(ticket.project).text}</small>
            {date ? <time dateTime={date}>{new Date(date).toLocaleDateString(undefined, { month: 'short', day: 'numeric' })}</time> : <StatusChip status={statusHere(ticket, work.user.me)}/>}
          </a>;
        })}
        {more && <small className="muted">More tickets not shown</small>}
      </section>;
    })}
  </div>;
}

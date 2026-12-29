import { useEffect, useRef, useState, type ComponentProps } from 'react';
import { announce, useAnnounce } from './announcer';
import { api } from './api';
import { date } from './dates';
import { WorkerSessions } from './operations';
import { ListError } from './page';
import { RecentPanel, RunSheet } from './tasks-and-schedules';

type InterruptedRun = { id: string; title?: string; thread_id?: string; submitter_name: string; agent?: string; computer?: string; updated_at: string };
type InterruptedPage = { jobs: InterruptedRun[]; recovery_needed: number; has_more: boolean };

export function Activity({ onOpen, ...sheet }: ComponentProps<typeof RunSheet> & { onOpen: (id: string) => void }) {
  const [page, setPage] = useState<InterruptedPage>();
  const [query, setQuery] = useState({ pages: 1 });
  const [error, setError] = useState('');
  const [loading, setLoading] = useState(false);
  const [message, setMessage] = useState('');
  useAnnounce(error, 'assertive');

  const refresh = useRef(() => {});
  // This effect comes first, so opening the page loads the list once.
  useEffect(() => refresh.current(), [sheet.jobs]);
  useEffect(() => {
    const controller = new AbortController();
    let busy = false;
    let again = false;
    async function load() {
      try {
        // Rebuild the visible pages together: another admin may have closed a run before the cursor.
        const jobs: InterruptedRun[] = [];
        for (let i = 0; i < query.pages; i++) {
          const after = jobs.length ? `&after=${encodeURIComponent(jobs.at(-1)!.id)}` : '';
          const next = await api<InterruptedPage>(`/v1/jobs?interrupted=true${after}`, { signal: controller.signal });
          if (controller.signal.aborted) return;
          if (!Array.isArray(next.jobs) || !Number.isSafeInteger(next.recovery_needed) || (next.has_more && !next.jobs.length)) throw new Error();
          jobs.push(...next.jobs);
          if (!next.has_more || i + 1 === query.pages) {
            setPage({ ...next, jobs });
            setError('');
            break;
          }
        }
      } catch {
        if (!controller.signal.aborted) setError('Factory could not load interrupted runs.');
      } finally {
        if (!controller.signal.aborted) setLoading(false);
      }
    }
    // A slow list finishes before the next refresh, or it would never show anything new.
    async function run() {
      if (busy) { again = true; return; }
      busy = true;
      do {
        again = false;
        await load();
      } while (again && !controller.signal.aborted);
      busy = false;
    }
    refresh.current = () => void run();
    setLoading(true);
    void run();
    return () => controller.abort();
  }, [query]);

  function resolved(result: string) {
    sheet.onCloseDetail();
    announce(result);
    setMessage(result);
    void sheet.refreshJobs();
  }
  return <>
    {message && <p className="muted" data-message="note">{message}</p>}
    {error && <ListError message={error} retry={() => setQuery({ ...query })}/>}
    {page && page.recovery_needed > 0 && <section className="panel" aria-labelledby="interrupted-title">
      <details className="worker-sessions-disclosure">
        <summary><h2 id="interrupted-title">Interrupted runs ({page.recovery_needed})</h2></summary>
        {page.jobs.map((run) => {
          const name = run.title || `Ticket by ${run.submitter_name}`;
          return <div className="interrupted-run" key={run.id}>
            <button type="button" className="quiet" onClick={() => { setMessage(''); onOpen(run.id); }}>
              <span>{name}</span>
              <span className="muted">{run.agent || 'Unknown agent'} · {run.computer || 'Unknown computer'} · <time dateTime={run.updated_at}>{date(run.updated_at)}</time></span>
            </button>
            {run.thread_id && <a aria-label={`Open ticket: ${name}`} href={`#request/${encodeURIComponent(run.thread_id)}`}>Open ticket</a>}
          </div>;
        })}
        {page.has_more && <button type="button" className="secondary" disabled={loading} onClick={() => setQuery({ pages: query.pages + 1 })}>Show more runs</button>}
      </details>
    </section>}
    <WorkerSessions csrf={sheet.csrf}/>
    <RecentPanel jobs={sheet.jobs} folded onOpen={onOpen} retry={sheet.refreshJobs}/>
    <RunSheet {...sheet} onResolved={resolved}/>
  </>;
}

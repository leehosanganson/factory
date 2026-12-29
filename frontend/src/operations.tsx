import { useCallback, useEffect, useRef, useState, type ReactNode } from 'react';
import { useAnnounce } from './announcer';
import { type ApiError, api } from './api';
import { useChangeRequest } from './change-request';
import { date, shortDate } from './dates';
import { Hint } from './hint';
import { confirmLayer } from './layer';
import { limitationWords } from './limitation-words';
import { ListError } from './page';
import { jobLabel } from './recent-requests';
import { checkSentence } from './check-results';
import { setupAgent } from './route';
import { plural, type Job } from './request-review';
import { jobStatus } from './status';

export type History = { events?: { at: string; type: string; stage?: string; state?: string }[] };
type WorkerSession = { id: string; principal_id: string; status: string; created_at: string; retired_at: string | null; heartbeat_at: string | null };
type WorkerSessionPage = { sessions?: WorkerSession[]; has_more?: boolean; next_created_at?: string; next_id?: string };

// useRecoveryCount reads how many requests need recovery. It is read again when refresh changes or on retry.
export function useRecoveryCount(refresh: number) {
  const [count, setCount] = useState<number | 'unavailable'>(0);
  const [attempt, setAttempt] = useState(0);
  const [retrying, setRetrying] = useState(false);

  useEffect(() => {
    const controller = new AbortController();
    async function load() {
      try {
        const summary = await api<{ recovery_needed?: unknown } | null>('/v1/operations', { signal: controller.signal });
        if (controller.signal.aborted) return;
        const value = summary?.recovery_needed;
        setCount(typeof value === 'number' && Number.isSafeInteger(value) && value >= 0 ? value : 'unavailable');
      } catch {
        if (!controller.signal.aborted) setCount('unavailable');
      }
    }
    void load().finally(() => { if (!controller.signal.aborted) setRetrying(false); });
    return () => controller.abort();
  }, [refresh, attempt]);
  return { count, retrying, retry: () => { setRetrying(true); setAttempt((value) => value + 1); } };
}

// Recovery is shown while a request needs recovery, or while that cannot be read: how many, then children, the requests
// to open. Factory's helper is mentioned only when it is in trouble, with or without a request to recover.
export function Recovery({ recovery: { count, retrying, retry }, refresh, csrf, children }: { recovery: ReturnType<typeof useRecoveryCount>; refresh: number; csrf: string; children: ReactNode }) {
  if (count === 0 && !retrying) return <HelperStatus csrf={csrf} refresh={refresh} alone/>;
  return <>
    <section className="panel recovery-panel" aria-labelledby="recovery-count-title">
      <div className="section-heading"><h2 id="recovery-count-title">Tickets needing recovery</h2><span className="recovery-count" data-message="note">{count === 'unavailable' ? 'Not loaded' : count}</span>
        {typeof count === 'number' && <Hint id="recovery-help" label="About recovery">A ticket needs recovery when Factory restarted while its work was running. Factory does not run it again, because it may already have changed something outside Factory. Open each ticket under Recent tickets and check what it did before choosing a recovery action.</Hint>}</div>
      {(count === 'unavailable' || retrying) && <p className="muted">Factory could not load this count. <button type="button" className="secondary" disabled={retrying} onClick={retry}>Try again</button></p>}
      <HelperStatus csrf={csrf} refresh={refresh}/>
    </section>
    {count !== 0 && children}
  </>;
}

type HelperCheck = { worker_online?: boolean; helper_checked_at?: string | null; helper_mode?: 'in_process' | 'separate'; execution_ready?: boolean };
type HelperLine = { text: string; link?: { label: string; href: string } };

const helperName = "Factory's helper, the program that carries out tickets,";
const helperRetryLimit = 3;
// helperFreshSeconds matches the server's worker_online window, so contact inside it is never called stale.
const helperFreshSeconds = 15;

// helperTrouble words what is wrong with the helper, from the server snapshot; the age is read from the browser clock.
// worker_online is the server's own freshness rule. An in-process helper sends no reports, so only its setup can be wrong,
// and not every separate helper checks in, so one that never did is not a fault.
function helperTrouble(check: HelperCheck, now: number): HelperLine | null {
  if (check.helper_mode === 'in_process') {
    return check.execution_ready ? null : { text: `${helperName} is part of this server, but agent setup is not finished, so tickets cannot be sent yet.`, link: { label: 'Finish agent setup', href: setupAgent } };
  }
  if (!check.helper_checked_at || check.worker_online) return null;
  const seconds = Math.max(0, Math.floor((now - Date.parse(check.helper_checked_at)) / 1000));
  // A recent report that does not match the server's settings revision is contact without confirmation: never call it "not checked in".
  if (seconds < helperFreshSeconds) return { text: `${helperName} checked in ${plural(seconds, 'second')} ago, but no agent is ready yet.`, link: { label: 'Open agent setup', href: setupAgent } };
  const since = seconds < 120 ? plural(seconds, 'second') : plural(Math.floor(seconds / 60), 'minute');
  return { text: `${helperName} has not checked in for ${since}. Check that its process is still running.` };
}

// HelperStatus polls the snapshot while the page is visible, keeps the last good answer through brief failures, and ignores responses that arrive out of order.
// It shows only a helper in trouble; alone gives that line its own panel.
function HelperStatus({ csrf, refresh, alone }: { csrf: string; refresh: number; alone?: boolean }) {
  const [state, setState] = useState<{ check?: HelperCheck; failures: number }>({ failures: 0 });
  const [now, setNow] = useState(() => Date.now());

  useEffect(() => {
    let active = true;
    let timer: number | undefined;
    let latest = 0;
    let applied = 0;
    let inFlight: AbortController | null = null;
    const stop = () => { if (timer !== undefined) window.clearInterval(timer); timer = undefined; };
    const load = () => {
      if (!active || document.hidden) return;
      const id = ++latest;
      inFlight?.abort();
      const controller = new AbortController();
      inFlight = controller;
      api<HelperCheck>('/v1/harness', { signal: controller.signal }, csrf)
        .then((value) => {
          if (!active || id < applied) return;
          applied = id;
          setState({ check: value, failures: 0 });
        })
        .catch((error: ApiError) => {
          if (!active || controller.signal.aborted || id < applied) return;
          if (error.status === 401 || error.status === 403) { stop(); setState((prev) => ({ ...prev, failures: helperRetryLimit })); return; }
          setState((prev) => ({ ...prev, failures: prev.failures + 1 }));
        });
    };
    const start = () => { if (timer === undefined && active) timer = window.setInterval(() => { setNow(Date.now()); load(); }, 5000); };
    const onVisibility = () => { if (document.hidden) { stop(); inFlight?.abort(); } else { load(); start(); } };
    setState((prev) => ({ ...prev, failures: 0 }));
    load();
    start();
    document.addEventListener('visibilitychange', onVisibility);
    return () => { active = false; stop(); inFlight?.abort(); document.removeEventListener('visibilitychange', onVisibility); };
  }, [csrf, refresh]);

  const line: HelperLine | null = state.check === undefined && state.failures === 0 ? null
    : state.check === undefined || state.failures >= helperRetryLimit ? { text: 'Factory could not read whether its helper is running. Try Refresh.' }
      : helperTrouble(state.check, now);
  if (!line) return null;
  // The text stays the muted body colour for contrast; the dot carries the state.
  const status = <div className="helper-status">
    <span className="helper-dot" aria-hidden="true" />
    <p className="muted">{line.text}{line.link && <> <a href={line.link.href}>{line.link.label}</a>.</>}</p>
  </div>;
  return alone ? <section className="panel helper-panel" aria-label="Helper">{status}</section> : status;
}

export function WorkerSessions({ csrf }: { csrf: string }) {
  const [sessions, setSessions] = useState<WorkerSession[]>([]);
  const [hasMore, setHasMore] = useState(false);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState('');
  const [loaded, setLoaded] = useState(false);
  const loadInProgress = useRef(false);
  const pageCursor = useRef<{ createdAt: string; id: string } | null>(null);
  const moreAvailable = useRef(false);

  const load = useCallback(async (older = false) => {
    if (loadInProgress.current || older && (!moreAvailable.current || !pageCursor.current)) return;
    loadInProgress.current = true;
    setLoading(true);
    setError('');
    try {
      const query = new URLSearchParams({ limit: '50' });
      if (older && pageCursor.current) {
        query.set('before_created_at', pageCursor.current.createdAt);
        query.set('before_id', pageCursor.current.id);
      }
      const page = await api<WorkerSessionPage>(`/v1/worker-sessions?${query.toString()}`, {}, csrf);
      const rows = page.sessions || [];
      setSessions((current) => older ? current.concat(rows) : rows);
      const nextCursor = page.has_more && page.next_created_at && page.next_id ? { createdAt: page.next_created_at, id: page.next_id } : null;
      pageCursor.current = nextCursor;
      moreAvailable.current = Boolean(page.has_more && nextCursor);
      setHasMore(Boolean(page.has_more && nextCursor));
      setLoaded(true);
    } catch (failure) {
      setError((failure as Error).message);
    } finally {
      loadInProgress.current = false;
      setLoading(false);
    }
  }, [csrf]);

  useEffect(() => { void load(); }, [load]);

  // The table is folded away by default, so the page starts with the work people set up. The count is the rows loaded so far.
  const count = loaded ? ` (${sessions.length}${hasMore ? '+' : ''})` : '';
  useAnnounce(error && `Could not load helper sessions: ${error}`, 'assertive');
  return (
    <section className="panel worker-sessions-panel" aria-labelledby="worker-sessions-title">
      <details className="worker-sessions-disclosure">
        <summary>
          <h2 id="worker-sessions-title">Helper sessions{count}</h2>
        </summary>
        <span className="muted" data-message="note">
          {loading ? 'Loading…' : ''}
        </span>
        {error && (
          <p className="error" data-message="error">
            Could not load helper sessions: {error}{' '}
            <button className="secondary" type="button" disabled={loading} onClick={() => void load()}>
              Retry
            </button>
          </p>
        )}
        {loaded && sessions.length === 0 && !error && (
          <p className="empty">No separate helpers.</p>
        )}
        {sessions.length > 0 && (
          <div className="worker-session-table-wrap">
            <table className="worker-session-table" role="table">
              <thead role="rowgroup">
                <tr role="row">
                  <th scope="col" role="columnheader">
                    Owner
                  </th>
                  <th scope="col" role="columnheader">
                    Session
                  </th>
                  <th scope="col" role="columnheader">
                    Status
                  </th>
                  <th scope="col" role="columnheader">
                    Connected
                  </th>
                  <th scope="col" role="columnheader">
                    Stopped
                  </th>
                  <th scope="col" role="columnheader">
                    Last seen
                    <Hint id="last-seen-help" label="About last seen">When this helper last checked in. It does not prove that the helper is running now.</Hint>
                  </th>
                </tr>
              </thead>
              <tbody role="rowgroup">
                {sessions.map((session) => (
                  <tr key={session.id} role="row">
                    <td data-label="Owner" role="cell">
                      {session.principal_id}
                    </td>
                    <td data-label="Session" role="cell">
                      {session.id}
                    </td>
                    <td data-label="Status" role="cell">
                      {session.status}
                    </td>
                    <td data-label="Connected" role="cell">
                      <time dateTime={session.created_at} title={date(session.created_at)}>{shortDate(session.created_at)}</time>
                    </td>
                    <td data-label="Stopped" role="cell">
                      {session.retired_at ? <time dateTime={session.retired_at} title={date(session.retired_at)}>{shortDate(session.retired_at)}</time> : '—'}
                    </td>
                    <td data-label="Last seen" role="cell">
                      {session.heartbeat_at ? <time dateTime={session.heartbeat_at} title={date(session.heartbeat_at)}>{shortDate(session.heartbeat_at)}</time> : '—'}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
        {hasMore && (
          <button className="secondary" type="button" disabled={loading} onClick={() => void load(true)}>
            Load older sessions
          </button>
        )}
      </details>
    </section>
  );
}

const runEvents: Record<string, string> = {
  queued: 'Waiting to start', running: 'Started', canceled: 'Stopped', failed: 'Failed', succeeded: 'Finished',
  workflow_progress: 'Progress update', terminal_snapshot: 'Final result',
};

export function JobDetail({ job, history, csrf, onRefresh, onResolved, onSaving }: { onSaving: (saving: boolean) => void; onResolved?: (result: string) => void; job: Job & { can_close?: boolean; close_check_failed?: boolean }; history: History; csrf: string; onRefresh: () => void }) {
  const cr = useChangeRequest();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  useAnnounce(error, 'assertive');
  const mounted = useRef(true);
  useEffect(() => { mounted.current = true; return () => { mounted.current = false; }; }, []);
  const field = (label: string, value?: string) => <div key={label}><span className="detail-label">{label}</span><span className="detail-value">{value || 'Not available'}</span></div>;
  const recoveryLabel = job.recovery_state === 'needs_operator' ? 'Needs an admin' : job.recovery_state === 'not_needed' ? 'Not needed' : 'Unavailable';
  const interrupted = !!onResolved && job.recovery_state === 'needs_operator';
  async function finish(outcome: 'failed' | 'canceled') {
    const word = outcome === 'failed' ? 'failed' : 'stopped';
    if (!onResolved || !await confirmLayer({ title: 'Mark this run as ' + word + '?', body: 'Check that work has stopped on the computer. This only records the result. It cannot be undone.', action: 'Mark as ' + word, danger: true }) || !mounted.current) return;
    onSaving(true);
    setBusy(true);
    setError('');
    try {
      await api(`/v1/jobs/${encodeURIComponent(job.id)}/disposition/${outcome}`, { method: 'POST' }, csrf);
      if (mounted.current) onResolved('Run marked as ' + word + '.');
    } catch (failure) {
      if (!mounted.current) return;
      if ((failure as ApiError).status === 409) onResolved('This run changed or can no longer be closed. Check Activity.');
      else setError('Factory could not confirm the result. Check the run before trying again.');
    } finally {
      onSaving(false);
      if (mounted.current) setBusy(false);
    }
  }
  async function cancel() {
    setBusy(true);
    setError('');
    try {
      await api(`/v1/jobs/${encodeURIComponent(job.id)}/cancel`, { method: 'POST' }, csrf);
      onRefresh();
    } catch (failure) {
      if (mounted.current) setError((failure as Error).message);
    } finally {
      if (mounted.current) setBusy(false);
    }
  }
  return (
    <section id="detail" className="panel detail" aria-labelledby="detail-title">
      <h2 id="detail-title" tabIndex={-1}>{jobLabel(job)}</h2>
      <details className="technical-details">
        <summary>More details</summary>
        <p>
          ID <span className="job-id">{job.id}</span>
        </p>
      </details>
      <div className="detail-grid">
        {field('Status', interrupted ? 'Interrupted' : jobStatus(job).word)}
        {!interrupted && field('Recovery', recoveryLabel)}
        {field('Submitted by', job.submitted_by)}
        {field('Created', date(job.created_at))}
        {field('Updated', date(job.updated_at))}
        {interrupted && field('Agent', job.agent)}
        {interrupted ? field('Computer', job.worker?.worker_id) : job.worker && field("Factory's helper", job.worker.worker_id)}
        {!interrupted && job.worker && field('Helper start ID', job.worker.boot_id)}
        {job.progress && field('Stage', `${job.progress.stage} · ${job.progress.state}`)}
        {job.provider && field(cr.title, `${job.provider.repository}${cr.prefix}${job.provider.number}`)}
      </div>
      {job.recovery_state === 'needs_operator' && <p className="muted">{interrupted
        ? 'Factory lost track of this run and won’t repeat it.'
        : 'Investigate this ticket before taking action. This signal does not prove the process stopped or that retrying is safe.'}</p>}
      {!interrupted && job.status === 'running' && job.progress && (
        <>
          <p>
            Current stage: {job.progress.stage} — {job.progress.state}
          </p>
          <div className="progress-track">
            <span />
          </div>
        </>
      )}
      {job.verification && (
        <>
          <h3>Verification</h3>
          {(job.verification.checks || []).map((check) => (
            <p key={check.name}>{checkSentence(check)}</p>
          ))}
          {(job.verification.limitations || []).map((limitation) => (
            <p className="muted" key={limitation}>
              {limitationWords[limitation] ?? limitation}
            </p>
          ))}
        </>
      )}
      {job.provider?.url && (
        <a href={job.provider.url} target="_blank" rel="noopener noreferrer">
          Open {cr.noun}
        </a>
      )}
      {interrupted && (job.close_check_failed ? (
        <ListError message="Factory could not check whether this run can be closed." retry={onRefresh}/>
      ) : job.can_close && !job.provider ? <div className="actions" aria-busy={busy}>
        {error && <p className="error" data-message="error">{error}</p>}
        <button className="secondary" type="button" disabled={busy} onClick={() => void finish('failed')}>Mark as failed</button>
        <button className="secondary" type="button" disabled={busy} onClick={() => void finish('canceled')}>Mark as stopped</button>
      </div> : <p className="muted">This run can’t be closed here. Check for changes outside Factory.</p>)}
      <h3>{interrupted ? 'Run history' : 'Lifecycle'}</h3>
      {history.events?.length ? (
        <ol className="event-list">
          {history.events.map((event, index) => (
            <li key={`${event.at}-${index}`}>
              {date(event.at)} · {interrupted ? runEvents[event.type] ?? 'Run update' : event.type}
              {event.stage ? ` · ${event.stage} ${event.state || ''}` : ''}
            </li>
          ))}
        </ol>
      ) : (
        <p className="muted">{interrupted ? 'No history available.' : 'No retained lifecycle events.'}</p>
      )}
      {!interrupted && !['succeeded', 'failed', 'canceled'].includes(job.status) && (
        <div className="actions">
          {error && <p className="error" data-message="error">{error}</p>}
          {['queued', 'running'].includes(job.status) && (
            <button className="danger" type="button" disabled={busy} onClick={() => void cancel()}>
              Request cancellation
            </button>
          )}
        </div>
      )}
    </section>
  );
}

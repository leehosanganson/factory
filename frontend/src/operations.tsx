import { useCallback, useEffect, useRef, useState } from 'react';
import { useAnnounce } from './announcer';
import { type ApiError, api } from './api';
import { useChangeRequest } from './change-request';
import { date, shortDate } from './dates';
import { limitationWords } from './limitation-words';
import { jobLabel } from './recent-requests';
import { checkSentence } from './check-results';
import { plural, type Job } from './request-review';
import { jobStatus } from './status';

export type History = { events?: { at: string; type: string; stage?: string; state?: string }[] };
type WorkerSession = { id: string; principal_id: string; status: string; created_at: string; retired_at: string | null; heartbeat_at: string | null };
type WorkerSessionPage = { sessions?: WorkerSession[]; has_more?: boolean; next_created_at?: string; next_id?: string };

export function RecoveryCount({ refresh, csrf }: { refresh: number; csrf: string }) {
  const [count, setCount] = useState<number | 'loading' | 'unavailable'>('loading');
  const [attempt, setAttempt] = useState(0);
  const [retrying, setRetrying] = useState(false);

  useEffect(() => {
    const controller = new AbortController();
    setCount('loading');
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

  // With nothing to recover this is one quiet line: the count, then how the helper is.
  return <section className={'panel recovery-panel' + (count === 0 && !retrying ? ' recovery-none' : '')} aria-labelledby="recovery-count-title">
    <div className="section-heading"><h2 id="recovery-count-title">Requests needing recovery</h2><span data-message="note">{count === 'loading' ? 'Loading…' : count === 'unavailable' ? 'Not loaded' : count}</span></div>
    <HelperStatus csrf={csrf} refresh={refresh} brief={count === 0 || count === 'loading'} />
    {(count === 'unavailable' || retrying) && <p className="muted">Factory could not load this count. <button type="button" className="secondary" disabled={retrying} onClick={() => { setRetrying(true); setAttempt((value) => value + 1); }}>Try again</button></p>}
    {typeof count === 'number' && count > 0 && <p className="muted">A request needs recovery when Factory restarted while its work was running. Factory does not run it again, because it may already have changed something outside Factory. Open each request under Recent requests and check what it did before choosing a recovery action.</p>}
  </section>;
}

type HelperCheck = { worker_online?: boolean; helper_checked_at?: string | null; helper_mode?: 'in_process' | 'separate'; execution_ready?: boolean };
type HelperLine = { tone: 'ok' | 'warn' | 'neutral'; text: string; short?: string; link?: { label: string; href: string } };

const helperName = "Factory's helper, the program that carries out requests,";
const helperReady = "Factory's helper is ready.";
const helperRetryLimit = 3;
// helperFreshSeconds matches the server's worker_online window, so contact inside it is never called stale.
const helperFreshSeconds = 15;

// helperStatusLine words the helper state from the server snapshot; the age is read from the browser clock.
// short is said instead while nothing needs attention. worker_online is the server's own freshness rule. An in-process helper sends no reports, so its line describes whether the server can take requests.
function helperStatusLine(check: HelperCheck, now: number): HelperLine {
  if (check.helper_mode === 'in_process') {
    if (check.execution_ready) return { tone: 'ok', text: `${helperName} is part of this server and takes requests while Factory is running.`, short: helperReady };
    return { tone: 'warn', text: `${helperName} is part of this server, but AI model setup is not finished, so requests cannot be sent yet.`, link: { label: 'Finish setup in AI model settings', href: '#harness' } };
  }
  if (!check.helper_checked_at) return { tone: 'neutral', text: "Factory has had no check-in from a separate helper, the program that carries out requests, since this server started. Not every helper checks in here; open a request under Recent requests to see whether it ran.", short: 'No helper has checked in yet. That is normal for some helpers.' };
  const seconds = Math.max(0, Math.floor((now - Date.parse(check.helper_checked_at)) / 1000));
  if (check.worker_online) return { tone: 'ok', text: `${helperName} is running. It checked in ${plural(seconds, 'second')} ago.`, short: helperReady };
  // A recent report that does not match the server's settings revision is contact without confirmation: never call it "not checked in".
  if (seconds < helperFreshSeconds) return { tone: 'warn', text: `${helperName} checked in ${plural(seconds, 'second')} ago, but its AI model settings are not confirmed yet.`, link: { label: 'Open AI model settings', href: '#harness' } };
  const since = seconds < 120 ? plural(seconds, 'second') : plural(Math.floor(seconds / 60), 'minute');
  return { tone: 'warn', text: `${helperName} has not checked in for ${since}. Check that its process is still running.` };
}

// HelperStatus polls the snapshot while the page is visible, keeps the last good answer through brief failures, and ignores responses that arrive out of order.
// brief is true while no request needs recovery: then a helper that is well gets one short line.
function HelperStatus({ csrf, refresh, brief }: { csrf: string; refresh: number; brief: boolean }) {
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

  if (state.check === undefined && state.failures === 0) return <StatusRow tone="neutral" text="Checking whether Factory's helper is running." />;
  if (state.check === undefined || state.failures >= helperRetryLimit) {
    return <StatusRow tone="warn" text="Factory could not read whether its helper is running. Try Refresh." />;
  }
  const line = helperStatusLine(state.check, now);
  return <StatusRow tone={line.tone} text={(brief && line.short) || line.text} link={line.link} />;
}

// StatusRow is a plain line beside the count; the dot carries the state, and the text stays the muted body colour for contrast.
function StatusRow({ tone, text, link }: HelperLine & { tone: HelperLine['tone'] }) {
  return <div className={`helper-status helper-status-${tone}`}>
    <span className="helper-dot" aria-hidden="true" />
    <p className="muted">{text}{link && <> <a href={link.href}>{link.label}</a>.</>}</p>
  </div>;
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
        <p className="muted">
          Helpers that have connected to Factory. The time last seen is a hint only; it does not prove a helper is running now.
        </p>
        {error && (
          <p className="error" data-message="error">
            Could not load helper sessions: {error}{' '}
            <button className="secondary" type="button" disabled={loading} onClick={() => void load()}>
              Retry
            </button>
          </p>
        )}
        {loaded && sessions.length === 0 && !error && (
          <p className="empty">No separately started helpers. A helper that runs inside this server has no session to list.</p>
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
                    Last seen (hint)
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
                    <td data-label="Last seen (hint)" role="cell">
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

export function JobDetail({ job, history, csrf, onRefresh }: { job: Job; history: History; csrf: string; onRefresh: () => void }) {
  const cr = useChangeRequest();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  useAnnounce(error, 'assertive');
  const mounted = useRef(true);
  useEffect(() => { mounted.current = true; return () => { mounted.current = false; }; }, []);
  const field = (label: string, value?: string) => <div key={label}><span className="detail-label">{label}</span><span className="detail-value">{value || 'Not available'}</span></div>;
  const recoveryLabel = job.recovery_state === 'needs_operator' ? 'Needs an admin' : job.recovery_state === 'not_needed' ? 'Not needed' : 'Unavailable';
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
      <h2 id="detail-title">{jobLabel(job)}</h2>
      <details className="technical-details">
        <summary>More details</summary>
        <p>
          ID <span className="job-id">{job.id}</span>
        </p>
      </details>
      <div className="detail-grid">
        {field('Status', jobStatus(job).word)}
        {field('Recovery', recoveryLabel)}
        {field('Submitted by', job.submitted_by)}
        {field('Created', date(job.created_at))}
        {field('Updated', date(job.updated_at))}
        {job.worker && field("Factory's helper", job.worker.worker_id)}
        {job.worker && field('Helper start ID', job.worker.boot_id)}
        {job.progress && field('Stage', `${job.progress.stage} · ${job.progress.state}`)}
        {job.provider && field(cr.title, `${job.provider.repository}${cr.prefix}${job.provider.number}`)}
      </div>
      {job.recovery_state === 'needs_operator' && (
        <p className="muted">
          Investigate this request before taking action. This signal does not prove the process stopped or that retrying is safe.
        </p>
      )}
      {job.status === 'running' && job.progress && (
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
            <p key={check.name}>{checkSentence(check, true)}</p>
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
      <h3>Lifecycle</h3>
      {history.events?.length ? (
        <ol className="event-list">
          {history.events.map((event, index) => (
            <li key={`${event.at}-${index}`}>
              {date(event.at)} · {event.type}
              {event.stage ? ` · ${event.stage} ${event.state || ''}` : ''}
            </li>
          ))}
        </ol>
      ) : (
        <p className="muted">No retained lifecycle events.</p>
      )}
      {!['succeeded', 'failed', 'canceled'].includes(job.status) && (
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

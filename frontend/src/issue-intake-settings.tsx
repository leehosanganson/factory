import { useEffect, useState } from 'react';

type IntakeSource = { alias: string; repository: string; label: string; enabled: boolean; last_checked_at?: string; last_error: string };

const base = '/ui/api/v1/intake';
const loadFailure = 'Factory could not load issue settings. Refresh the page to try again.';
const saveFailure = 'Factory could not save this issue setting. Try again.';

// RequestFailure keeps the server's plain message for the screen.
class RequestFailure extends Error {
  constructor(readonly status: number, message: string) { super(message); }
}

async function call<T>(csrf: string, path: string, method = 'GET', body?: unknown): Promise<T> {
  const headers: Record<string, string> = {};
  if (body !== undefined) headers['Content-Type'] = 'application/json';
  if (method !== 'GET') headers['X-CSRF-Token'] = csrf;
  const response = await fetch(`${base}${path}`, { method, headers, credentials: 'same-origin', cache: 'no-store', body: body === undefined ? undefined : JSON.stringify(body) });
  const value = await response.json().catch(() => ({}));
  if (!response.ok) throw new RequestFailure(response.status, value.error?.message || '');
  return value as T;
}

// The Controller records a short code for the last check; the page turns it into a sentence.
function lastErrorText(code: string): string {
  switch (code) {
    case '': return '';
    case 'issues_forbidden': return 'GitHub would not let Factory read issues. Your token needs Issues: Read and write.';
    case 'token_rejected': return 'GitHub did not accept the token. Reconnect GitHub above.';
    case 'rate_limited': return 'GitHub asked Factory to slow down. It will try again later.';
    case 'poller_busy': return 'Another Factory process is checking issues right now. Factory will try again.';
    case 'project_disconnected': return 'This repository is no longer connected. Add it again to keep checking its issues.';
    case 'owner_changed': return 'Another Factory process already watches this label. Ask your administrator.';
    default: return 'Factory could not check GitHub issues. It will try again.';
  }
}

function minutesAgo(iso: string, now: number): string {
  const seconds = Math.max(0, Math.floor((now - Date.parse(iso)) / 1000));
  if (seconds < 60) return 'less than a minute ago';
  const minutes = Math.floor(seconds / 60);
  if (minutes < 60) return `${minutes} ${minutes === 1 ? 'minute' : 'minutes'} ago`;
  const hours = Math.floor(minutes / 60);
  return `${hours} ${hours === 1 ? 'hour' : 'hours'} ago`;
}

// IssueIntakeSettings lets the operator start Factory work from labelled GitHub issues, one row per connected project.
export function IssueIntakeSettings({ csrf }: { csrf: string }) {
  const [sources, setSources] = useState<IntakeSource[]>();
  const [unavailable, setUnavailable] = useState<{ reason: string }>();
  const [loadError, setLoadError] = useState('');
  const [labels, setLabels] = useState<Record<string, string>>({});
  const [busy, setBusy] = useState('');
  const [notices, setNotices] = useState<Record<string, string>>({});
  const [errors, setErrors] = useState<Record<string, string>>({});
  const [now] = useState(() => Date.now());

  useEffect(() => {
    const controller = new AbortController();
    const load = async () => {
      try {
        const response = await fetch(base, { credentials: 'same-origin', cache: 'no-store', signal: controller.signal });
        const value = await response.json().catch(() => ({}));
        if (response.status === 404) return;
        if (response.status === 503) { setUnavailable({ reason: value.error?.message || 'Issue intake needs PostgreSQL persistence.' }); return; }
        if (!response.ok) throw new RequestFailure(response.status, loadFailure);
        if (!controller.signal.aborted) {
          const list: IntakeSource[] = value.sources || [];
          setSources(list);
          setLabels(Object.fromEntries(list.map((item) => [item.alias, item.label])));
        }
      } catch (cause) {
        if (!controller.signal.aborted) setLoadError(cause instanceof RequestFailure && cause.message ? cause.message : loadFailure);
      }
    };
    void load();
    return () => controller.abort();
  }, [csrf]);

  // save stores one project's enabled state and label, then shows the saved row and a short notice.
  const save = async (item: IntakeSource, enabled: boolean, label: string, notice: string) => {
    setBusy(item.alias);
    setErrors((current) => ({ ...current, [item.alias]: '' }));
    setNotices((current) => ({ ...current, [item.alias]: '' }));
    try {
      const saved = await call<IntakeSource>(csrf, `/${encodeURIComponent(item.alias)}`, 'PUT', { enabled, label });
      setSources((current) => (current || []).map((row) => (row.alias === item.alias ? saved : row)));
      setLabels((current) => ({ ...current, [item.alias]: saved.label }));
      setNotices((current) => ({ ...current, [item.alias]: notice }));
    } catch (cause) {
      setErrors((current) => ({ ...current, [item.alias]: cause instanceof RequestFailure && cause.message ? cause.message : saveFailure }));
    } finally {
      setBusy('');
    }
  };

  if (unavailable) {
    return <section className="panel narrow github-settings issue-intake" aria-labelledby="issue-intake-title">
      <h2 id="issue-intake-title">Start work from GitHub issues</h2>
      <p>{unavailable.reason}</p>
    </section>;
  }

  return <section className="panel narrow github-settings issue-intake" aria-labelledby="issue-intake-title">
    <h2 id="issue-intake-title">Start work from GitHub issues</h2>
    {loadError && <p className="error" role="alert">{loadError}</p>}
    {!sources && !loadError && <p role="status">Loading issue settings...</p>}
    {sources && sources.length === 0 && <p className="muted">Connect GitHub and add a repository to start work from its issues.</p>}
    {sources?.map((item) => {
      const label = labels[item.alias] ?? item.label;
      const error = errors[item.alias];
      const checked = item.last_checked_at ? `Last checked ${minutesAgo(item.last_checked_at, now)}.` : 'Factory has not checked yet.';
      const problem = lastErrorText(item.last_error);
      const status = [notices[item.alias], checked].filter(Boolean).join(' ');
      return <div className="issue-intake-project" key={item.alias}>
        <h3>{item.repository}</h3>
        <p>When someone adds the label <code>{item.label}</code> to an open issue in this project, Factory creates a request from the issue and starts work. The issue's text is used as the task. Factory checks about once a minute. The new request appears on the board under Work.</p>
        <label className="issue-intake-toggle">
          <input type="checkbox" role="switch" checked={item.enabled} disabled={busy === item.alias} onChange={(event) => void save(item, event.target.checked, label.trim() || item.label, event.target.checked ? 'Turned on.' : 'Turned off.')} />
          <span>{item.enabled ? 'On' : 'Off'} for this project</span>
        </label>
        <p className="muted issue-intake-note">Changing the switch saves at once.</p>
        <form className="github-form" onSubmit={(event) => { event.preventDefault(); void save(item, item.enabled, label.trim(), 'Label saved.'); }}>
          <label htmlFor={`issue-label-${item.alias}`}>Label to watch</label>
          <input id={`issue-label-${item.alias}`} value={label} onChange={(event) => setLabels((current) => ({ ...current, [item.alias]: event.target.value }))} autoComplete="off" spellCheck={false} disabled={busy === item.alias} aria-invalid={error ? true : undefined}/>
          <p className="muted">When the request is created, Factory removes <code>{item.label}</code> from the issue. It does not close the issue or add a comment.</p>
          <div className="actions"><button type="submit" className="secondary" disabled={busy === item.alias || label.trim() === ''}>Save label</button></div>
        </form>
        <p role="status" className="muted">{status}</p>
        {problem && <p className="github-field-error" role="alert">{problem}</p>}
        {error && <p className="github-field-error" role="alert">{error}</p>}
      </div>;
    })}
  </section>;
}

import { useEffect, useState } from 'react';

type IntakeSource = { alias: string; repository: string; label: string; enabled: boolean; last_checked_at?: string; last_error: string };
type GitHubState = { available: boolean; connected: boolean };

const base = '/ui/api/v1/intake';
const githubBase = '/ui/api/v1/github';
const loadFailure = 'Factory could not load issue settings. Refresh the page to try again.';
const saveFailure = 'Factory could not save this issue setting. Try again.';
const unavailableText = "This copy of Factory can't start work from GitHub issues yet. Ask whoever runs Factory to turn it on.";
const notSetUpText = "GitHub isn't set up for this copy of Factory, so it can't watch issues. Ask whoever runs Factory.";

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

// IssueIntakeSettings lets the operator start Factory work from labelled GitHub issues, one block per connected project.
export function IssueIntakeSettings({ csrf }: { csrf: string }) {
  const [sources, setSources] = useState<IntakeSource[]>();
  const [github, setGitHub] = useState<GitHubState>();
  const [unavailable, setUnavailable] = useState(false);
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
        const [githubResponse, response] = await Promise.all([
          fetch(githubBase, { credentials: 'same-origin', cache: 'no-store', signal: controller.signal }),
          fetch(base, { credentials: 'same-origin', cache: 'no-store', signal: controller.signal }),
        ]);
        if (controller.signal.aborted) return;
        if (response.status === 404) return;
        if (response.status === 503) { setUnavailable(true); return; }
        const value = await response.json().catch(() => ({}));
        const githubValue = await githubResponse.json().catch(() => ({}));
        if (!response.ok || !githubResponse.ok) throw new RequestFailure(response.status, loadFailure);
        const list: IntakeSource[] = value.sources || [];
        setGitHub({ available: Boolean(githubValue.available), connected: Boolean(githubValue.connected) });
        setSources(list);
        setLabels(Object.fromEntries(list.map((item) => [item.alias, item.label])));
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

  const heading = <>
    <p className="eyebrow">Issue intake</p>
    <h1 id="issue-intake-title">Start work from GitHub issues</h1>
  </>;

  if (unavailable) {
    return <section className="panel narrow github-settings issue-intake" aria-labelledby="issue-intake-title">
      {heading}
      <p>{unavailableText}</p>
    </section>;
  }

  if (github && !github.available) {
    return <section className="panel narrow github-settings issue-intake" aria-labelledby="issue-intake-title">
      {heading}
      <p>{notSetUpText}</p>
    </section>;
  }

  const connected = Boolean(github?.connected);

  return <section className="panel narrow github-settings issue-intake" aria-labelledby="issue-intake-title">
    {heading}
    <p>Turn on a project to start work from its issues. Adding its label to an open issue starts a request from that issue.</p>
    <ul className="issue-intake-points">
      <li>Factory checks each project about once a minute. Only open issues count.</li>
      <li>The new request appears on the board under Work.</li>
      <li>Anyone who can add the label can start agent work with that issue's text, so only people trusted to start work should be able to add it.</li>
    </ul>
    {loadError && <p className="error" role="alert">{loadError}</p>}
    {!sources && !loadError && <p role="status">Loading issue settings...</p>}
    {sources && sources.length === 0 && <p className="muted">Add a repository above to start work from its issues.</p>}
    {sources && sources.length > 0 && !connected && <p className="github-field-error" role="alert">Connect GitHub above first.</p>}
    {sources?.map((item) => {
      const label = labels[item.alias] ?? item.label;
      const error = errors[item.alias];
      const checked = item.last_checked_at ? `Last checked ${minutesAgo(item.last_checked_at, now)}.` : 'Factory has not checked yet.';
      const problem = item.enabled ? lastErrorText(item.last_error) : '';
      const status = item.enabled ? [notices[item.alias], checked].filter(Boolean).join(' ') : [notices[item.alias], 'Off. Factory is not checking this project.'].filter(Boolean).join(' ');
      const switchDisabled = busy === item.alias || !connected;
      return <div className="issue-intake-project" key={item.alias}>
        <h2>{item.repository}</h2>
        <label className="issue-intake-toggle">
          <input
            type="checkbox"
            role="switch"
            className="issue-intake-switch"
            aria-label={`Start work from issues in ${item.repository}`}
            checked={item.enabled}
            disabled={switchDisabled}
            onChange={(event) => void save(item, event.target.checked, label.trim() || item.label, event.target.checked ? 'Turned on.' : 'Turned off.')}
          />
          <span className="issue-intake-name">Start work from issues</span>
          <span className="issue-intake-state">{item.enabled ? 'On' : 'Off'}</span>
        </label>
        <form className="github-form" onSubmit={(event) => { event.preventDefault(); void save(item, item.enabled, label.trim(), 'Label saved.'); }}>
          <label htmlFor={`issue-label-${item.alias}`}>Label to watch</label>
          <input id={`issue-label-${item.alias}`} value={label} onChange={(event) => setLabels((current) => ({ ...current, [item.alias]: event.target.value }))} autoComplete="off" spellCheck={false} disabled={busy === item.alias} aria-invalid={error ? true : undefined}/>
          <p className="muted issue-intake-note">{item.enabled ? <>When the request is created, Factory removes <code>{item.label}</code> from the issue. It does not close the issue or add a comment.</> : <>This label takes effect when you turn intake on.</>}</p>
          <div className="actions"><button type="submit" className="secondary" disabled={busy === item.alias || label.trim() === ''} aria-describedby={busy !== item.alias && label.trim() === '' ? `issue-label-reason-${item.alias}` : undefined}>Save label</button>{busy !== item.alias && label.trim() === '' && <p className="muted disabled-reason" id={`issue-label-reason-${item.alias}`}>Enter a label to watch.</p>}</div>
        </form>
        <p role="status" className="muted">{status}</p>
        {problem && <p className="github-field-error" role="alert">{problem}</p>}
        {error && <p className="github-field-error" role="alert">{error}</p>}
      </div>;
    })}
  </section>;
}

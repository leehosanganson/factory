import { useEffect, useState } from 'react';
import type { ReactNode } from 'react';
import { reportIntakeNeedsToken, useIntakeStore } from './github-settings';
import { announce, useAnnounce } from './announcer';

type IntakeSource = { alias: string; repository: string; label: string; enabled: boolean; last_checked_at?: string; last_error: string };
type GitHubState = { available: boolean; connected: boolean };

const base = '/ui/api/v1/intake';
const githubBase = '/ui/api/v1/github';
const loadFailure = 'Factory could not load issue settings.';
const saveFailure = 'Factory could not save this issue setting. Try again.';
// Codes that mean the GitHub token needs replacing; the GitHub card shows the matching next step.
const tokenCodes = ['token_rejected', 'issues_forbidden'];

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
    case 'issues_forbidden':
    case 'token_rejected': return 'GitHub needs a new token (the key Factory uses to reach GitHub). Create one, then disconnect and paste it.';
    case 'rate_limited': return 'GitHub asked Factory to slow down. It will try again later.';
    case 'poller_busy': return 'Another Factory process is checking issues right now. Factory will try again. If this keeps happening, close the other Factory copy that uses this database.';
    case 'project_disconnected': return 'This project is no longer connected. Add it again to keep checking its issues.';
    case 'owner_changed': return 'Another copy of Factory already uses this label for this project. Pick a different label in Label to watch.';
    default: return 'Factory could not check GitHub issues. It will try again.';
  }
}

// problemAction gives the one step that fixes a problem on this page. Token and permission fixes live in the GitHub card.
function problemAction(code: string, repository: string): ReactNode {
  switch (code) {
    case 'issues_forbidden':
    case 'token_rejected': return <div className="issue-intake-actions"><button type="button" className="secondary" onClick={() => { window.location.hash = '#settings/code/github-new-token'; }}>Fix this in GitHub settings</button></div>;
    case 'project_disconnected': return <div className="issue-intake-actions"><button type="button" onClick={() => { window.location.hash = '#settings/code/github-repository'; }}>{`Add ${repository} again`}</button></div>;
    default: return null;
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
export function IssueIntakeSettings({ csrf, monitorOnly }: { csrf: string; monitorOnly: boolean }) {
  const [sources, setSources] = useState<IntakeSource[]>();
  const [github, setGitHub] = useState<GitHubState>();
  const [unavailable, setUnavailable] = useState(false);
  const [starting, setStarting] = useState(false);
  const [hidden, setHidden] = useState(false);
  const [attempt, setAttempt] = useState(0);
  const [loadError, setLoadError] = useState('');
  const [labels, setLabels] = useState<Record<string, string>>({});
  const [busy, setBusy] = useState('');
  const [notices, setNotices] = useState<Record<string, string>>({});
  const [errors, setErrors] = useState<Record<string, string>>({});
  const [now] = useState(() => Date.now());
  const gitHubVersion = useIntakeStore().version;

  useEffect(() => {
    const controller = new AbortController();
    setUnavailable(false); setStarting(false); setLoadError(''); setHidden(false);
    const load = async () => {
      try {
        const [githubResponse, response] = await Promise.all([
          fetch(githubBase, { credentials: 'same-origin', cache: 'no-store', signal: controller.signal }),
          fetch(base, { credentials: 'same-origin', cache: 'no-store', signal: controller.signal }),
        ]);
        if (controller.signal.aborted) return;
        // Without the GitHub connection's routes, this copy has no intake card to show.
        if (response.status === 404) { setHidden(true); return; }
        if (response.status === 503) {
          // Only durable_store_required means this copy lacks the PostgreSQL store; other 503s are a start-up or busy moment.
          const value = await response.json().catch(() => ({}));
          if (!controller.signal.aborted) {
            if (value.error?.code === 'durable_store_required') setUnavailable(true);
            else setStarting(true);
          }
          return;
        }
        const value = await response.json().catch(() => ({}));
        const githubValue = await githubResponse.json().catch(() => ({}));
        if (controller.signal.aborted) return;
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
  }, [csrf, attempt, gitHubVersion]);

  useEffect(() => () => reportIntakeNeedsToken(false), []);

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
      announce(notice);
    } catch (cause) {
      const message = cause instanceof RequestFailure && cause.message ? cause.message : saveFailure;
      setErrors((current) => ({ ...current, [item.alias]: message }));
      announce(message, 'assertive');
    } finally {
      setBusy('');
    }
  };

  // One place reports whether the GitHub card should show its token notice, after each change to the GitHub state or the rows.
  useEffect(() => {
    reportIntakeNeedsToken(Boolean(github?.connected) && Boolean(sources?.some((item) => item.enabled && tokenCodes.includes(item.last_error))));
  }, [github, sources]);

  const heading = <>
    <p className="eyebrow">Issue intake</p>
    <h2 id="issue-intake-title">Start work from GitHub issues</h2>
  </>;

  useAnnounce(starting && 'Factory is starting or busy, so issue settings cannot be loaded yet.', 'assertive');
  useAnnounce(loadError, 'assertive');
  useAnnounce(!sources && !loadError && !starting && 'Loading issue settings', 'polite', 1000);

  // Keep the token notice in sync on Code, without rendering the intake form there.
  if (hidden || monitorOnly) return null;

  if (unavailable) {
    return <section className="panel narrow github-settings issue-intake" aria-labelledby="issue-intake-title">
      {heading}
      <p>GitHub issue checking isn't available in this copy of Factory.</p>
    </section>;
  }

  if (starting) {
    return <section className="panel narrow github-settings issue-intake" aria-labelledby="issue-intake-title">
      {heading}
      <p data-message="note">Factory is starting or busy, so issue settings cannot be loaded yet. Wait a moment, then select Try again.</p>
      <div className="actions"><button type="button" onClick={() => setAttempt((current) => current + 1)}>Try again</button></div>
    </section>;
  }

  if (github && !github.available) {
    return <section className="panel narrow github-settings issue-intake" aria-labelledby="issue-intake-title">
      {heading}
      <p>GitHub isn't set up for this copy of Factory, so it can't watch issues. Start Factory with the desktop launcher, or ask the person who set it up to turn on GitHub.</p>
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
    {loadError && <>
      <p className="github-field-error" data-message="error">{loadError}</p>
      <div className="actions"><button type="button" onClick={() => setAttempt((current) => current + 1)}>Try again</button></div>
    </>}
    {!sources && !loadError && <p data-message="note">Loading issue settings...</p>}
    {sources && sources.length === 0 && <p className="muted">Add a repository in Code settings to start work from its issues.</p>}
    {sources && sources.length > 0 && !connected && <div className="issue-intake-help">
      <p className="github-field-error" data-message="error">Connect GitHub first, in Code settings.</p>
      <div className="issue-intake-actions"><button type="button" className="secondary" onClick={() => { window.location.hash = '#settings/code/github-token'; }}>Fix this in GitHub settings</button></div>
    </div>}
    {connected && sources?.map((item) => {
      const label = labels[item.alias] ?? item.label;
      const error = errors[item.alias];
      const checked = item.last_checked_at ? `Last checked ${minutesAgo(item.last_checked_at, now)}.` : 'Factory has not checked yet.';
      const problem = item.enabled ? lastErrorText(item.last_error) : '';
      const action = item.enabled ? problemAction(item.last_error, item.repository) : null;
      const hideChecked = tokenCodes.includes(item.last_error) || item.last_error === 'project_disconnected';
      const status = item.enabled ? [notices[item.alias], hideChecked ? '' : checked].filter(Boolean).join(' ') : [notices[item.alias], 'Off. Factory is not checking this project.'].filter(Boolean).join(' ');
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
          <p className="muted issue-intake-note">{item.enabled ? <>When the request is created, Factory removes <code>{item.label}</code> from the issue. It does not close the issue or add a comment. When the change's pull request opens, it names the issue, so GitHub links the pull request on the issue's page.</> : <>This label takes effect when you turn intake on.</>}</p>
          <div className="actions"><button type="submit" disabled={busy === item.alias || label.trim() === ''} aria-describedby={busy !== item.alias && label.trim() === '' ? `issue-label-reason-${item.alias}` : undefined}>Save label</button>{busy !== item.alias && label.trim() === '' && <p className="muted disabled-reason" id={`issue-label-reason-${item.alias}`}>Enter a label to watch.</p>}</div>
        </form>
        <p data-message="note" className="muted">{status}</p>
        {problem && <p className="github-field-error" data-message="error">{problem}</p>}
        {action}
        {error && <p className="github-field-error" data-message="error">{error}</p>}
      </div>;
    })}
  </section>;
}

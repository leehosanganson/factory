import { Hint } from './hint';
import { Icon } from './icons';
import { Breakable, ListError } from './page';
import { GitHubNotReady, readGitHub } from './project-source';
import { useEffect, useRef, useState } from 'react';
import type { ReactNode } from 'react';
import { reportIntakeNeedsToken, useIntakeStore } from './github-settings';
import { announce, useAnnounce } from './announcer';

type IntakeSource = { alias: string; repository: string; label: string; enabled: boolean; last_checked_at?: string; last_error: string };
type GitHubState = { available: boolean; connected: boolean };

const base = '/ui/api/v1/intake';
const loadFailure = 'Factory could not load issue settings. Check your connection.';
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
    case 'owner_changed': return 'Another copy of Factory already uses this label for this project.';
    case 'owner_no_access': return 'The person these issues are for cannot open this project.';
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
  const [editing, setEditing] = useState('');
  const [notices, setNotices] = useState<Record<string, string>>({});
  const [errors, setErrors] = useState<Record<string, string>>({});
  const returnFocus = useRef('');
  const field = useRef<HTMLInputElement>(null);
  useEffect(() => {
    if (editing) field.current?.focus();
    else if (returnFocus.current) document.getElementById(returnFocus.current)?.focus();
  }, [editing]);
  const editLabel = (item: IntakeSource) => {
    returnFocus.current = 'edit-label-' + item.alias;
    setEditing(item.alias);
    if (editing === item.alias) field.current?.focus();
  };
  const cancel = (item: IntakeSource) => {
    setLabels(current => ({ ...current, [item.alias]: item.label }));
    setErrors(current => ({ ...current, [item.alias]: '' }));
    setEditing('');
  };
  const gitHubVersion = useIntakeStore().version;

  useEffect(() => {
    const controller = new AbortController();
    setUnavailable(false); setStarting(false); setLoadError(''); setHidden(false);
    const load = async () => {
      try {
        const [githubValue, response] = await Promise.all([
          readGitHub(controller.signal),
          fetch(base, { credentials: 'same-origin', cache: 'no-store', signal: controller.signal }),
        ]);
        if (controller.signal.aborted) return;
        if (githubValue.available === false) { setGitHub({ available: false, connected: false }); return; }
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
        if (controller.signal.aborted) return;
        if (!response.ok) throw new Error(loadFailure);
        const list: IntakeSource[] = value.sources || [];
        setGitHub({ available: Boolean(githubValue.available), connected: Boolean(githubValue.connected) });
        setSources(list);
        setLabels(Object.fromEntries(list.map((item) => [item.alias, item.label])));
      } catch (cause) {
        if (controller.signal.aborted) return;
        if (cause instanceof GitHubNotReady) setStarting(true);
        else setLoadError(loadFailure);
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
      if (enabled === item.enabled) {
        setEditing('');
        setLabels((current) => ({ ...current, [item.alias]: saved.label }));
      }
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


  useAnnounce(starting && 'Factory is starting or busy, so issue settings cannot be loaded yet.', 'assertive');
  useAnnounce(loadError, 'assertive');
  useAnnounce(!sources && !loadError && !hidden && !monitorOnly && !unavailable && !github && !starting && 'Loading issue settings', 'polite', 1000);

  // Keep the token notice in sync on Code, without rendering the intake form there.
  if (monitorOnly) return null;
  if (hidden) return <p>Issue intake isn’t available on this server. <a href="#github">GitHub settings</a></p>;

  if (unavailable) {
    return <section className="panel narrow github-settings issue-intake" aria-labelledby="settings-title">
      <p>GitHub issue checking isn't available in this copy of Factory.</p>
    </section>;
  }

  if (starting) {
    return <section className="panel narrow github-settings issue-intake" aria-labelledby="settings-title">
      <ListError message="Factory is starting or busy. Wait a moment." retry={() => setAttempt(current => current + 1)}/>
    </section>;
  }

  if (github && !github.available) {
    return <section className="panel narrow github-settings issue-intake" aria-labelledby="settings-title">
      <p>GitHub isn’t set up on this server. <a href="#github">GitHub settings</a></p>
    </section>;
  }

  const connected = Boolean(github?.connected);

  return <section className="panel narrow github-settings issue-intake" aria-labelledby="settings-title">
    {loadError && <ListError message={loadError} retry={() => setAttempt(current => current + 1)}/>}
    {connected && Boolean(sources?.length) && <>
      <div className="label-hint intake-access">
        <Icon name="shield"/>Anyone who can add the label can start agent work.
        <Hint label="How issue intake works" id="intake-help">Factory checks open issues about once a minute. A matching label starts a request on the board. Factory removes the label without closing or commenting on the issue. GitHub links the pull request to the issue. Limit access to people you trust.</Hint>
      </div>
    </>}
    {!sources && !loadError && <p data-message="note">Loading issue settings...</p>}
    {sources && !connected && <p>Factory needs GitHub to watch issues. <a className="intake-next" href={sources.length ? '#settings/code/github-token' : '#github'}>Connect GitHub</a></p>}
    {sources && connected && !sources.length && <a className="intake-next" href="#github">Add a repository</a>}
    {connected && sources?.map((item) => {
      const label = labels[item.alias] ?? item.label;
      const error = errors[item.alias];
      const problem = item.enabled ? lastErrorText(item.last_error) : '';
      const action = item.enabled ? problemAction(item.last_error, item.repository) : null;
      const status = notices[item.alias];
      const expanded = editing === item.alias;
      return <div className="issue-intake-project" key={item.alias}>
        <div className="intake-row">
          <h2><Breakable name={item.repository}/></h2>
          {status && <span data-message="note" className="muted">{status}</span>}
          <button className="secondary" type="button" id={`edit-label-${item.alias}`} aria-label={`Edit label ${item.label} for ${item.repository}`} aria-expanded={expanded} disabled={!!busy}
            onClick={() => expanded ? cancel(item) : editLabel(item)}>{item.label}</button>
        <label className="issue-intake-toggle">
          <input
            type="checkbox"
            role="switch"
            className="issue-intake-switch"
            aria-label={`Start work from issues in ${item.repository}: ${item.enabled ? 'On' : 'Off'}`}
            checked={item.enabled}
            disabled={!!busy}
            onChange={(event) => void save(item, event.target.checked, item.label, event.target.checked ? 'Turned on.' : 'Turned off.')}
          />
        </label>
        </div>
        {expanded && <form className="github-form" onSubmit={(event) => { event.preventDefault(); if (label.trim() && label.trim() !== item.label && !busy) void save(item, item.enabled, label.trim(), 'Label saved.'); }}>
          <label htmlFor={`issue-label-${item.alias}`}>Label to watch</label>
          <input ref={field} id={`issue-label-${item.alias}`} value={label} onChange={(event) => setLabels((current) => ({ ...current, [item.alias]: event.target.value }))} autoComplete="off" spellCheck={false} disabled={busy === item.alias} aria-invalid={error ? true : undefined}/>
          {!item.enabled && <p className="muted">This label takes effect when you turn intake on.</p>}
          <div className="actions">{label.trim() !== item.label && <button className="secondary" type="submit" disabled={!!busy || !label.trim()}>Save label</button>}<button type="button" className="secondary" disabled={!!busy} onClick={() => cancel(item)}>Cancel</button></div>
        </form>}
        {problem && <p className="github-field-error" data-message="error">{problem}{item.last_error === 'owner_changed' && <> <button type="button" className="secondary" disabled={!!busy} onClick={() => editLabel(item)}>Change the label</button></>}</p>}
        {action}
        {error && <p className="github-field-error" data-message="error">{error}</p>}
      </div>;
    })}
  </section>;
}

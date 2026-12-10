import { useEffect, useState } from 'react';
import type { FormEvent } from 'react';
import { githubTokenLink, tokenPage } from './github-token-link';

type Repository = { alias: string; repository: string; base_branch: string };
type GitHubStatus = { available: boolean; connected: boolean; login?: string; token_last_four?: string; projects: Repository[] };
type Confirm = { kind: 'disconnect' } | { kind: 'remove'; alias: string; repository: string } | null;
type Field = 'token' | 'repository' | 'general';
type Errors = Partial<Record<Field, string>>;

const base = '/ui/api/v1/github';
const loadFailure = 'Factory could not load your GitHub settings. Refresh the page to try again.';

// RequestFailure keeps the server's plain message for the screen; the HTTP status never reaches the page.
class RequestFailure extends Error {
  constructor(readonly status: number, message: string) { super(message); }
}

async function call<T>(csrf: string, path: string, method = 'GET', body?: Record<string, string>): Promise<T> {
  const headers: Record<string, string> = {};
  if (body) headers['Content-Type'] = 'application/json';
  if (method !== 'GET') headers['X-CSRF-Token'] = csrf;
  const response = await fetch(`${base}${path}`, { method, headers, credentials: 'same-origin', cache: 'no-store', body: body ? JSON.stringify(body) : undefined });
  const value = await response.json().catch(() => ({}));
  if (!response.ok) throw new RequestFailure(response.status, value.error?.message || '');
  return value as T;
}

// Turns a failed request into a sentence the operator can act on.
function explain(cause: unknown, fallback: string): string {
  if (cause instanceof TypeError) return 'Could not reach Factory. Check your connection, then try again.';
  if (cause instanceof RequestFailure && cause.message) return cause.message;
  return fallback;
}

// GitHubSettings lets the operator connect a GitHub token and choose the
// repositories that finished work may open pull requests in.
export function GitHubSettings({ csrf, onRepositoriesChanged }: { csrf: string; onRepositoriesChanged: () => void }) {
  const [status, setStatus] = useState<GitHubStatus>();
  const [missing, setMissing] = useState(false);
  const [loadError, setLoadError] = useState('');
  const [token, setToken] = useState('');
  const [repository, setRepository] = useState('');
  const [confirm, setConfirm] = useState<Confirm>(null);
  const [busy, setBusy] = useState(false);
  const [note, setNote] = useState('');
  const [errors, setErrors] = useState<Errors>({});

  useEffect(() => {
    const controller = new AbortController();
    const load = async () => {
      try {
        const response = await fetch(base, { credentials: 'same-origin', cache: 'no-store', signal: controller.signal });
        // A Controller without the GitHub connection (or a proxy that hides it) answers 404 or 503.
        if (response.status === 404 || response.status === 503) { setMissing(true); return; }
        if (!response.ok) throw new RequestFailure(response.status, loadFailure);
        const value: GitHubStatus = await response.json();
        if (!controller.signal.aborted) setStatus(value);
      } catch (cause) {
        if (!controller.signal.aborted) setLoadError(explain(cause, loadFailure));
      }
    };
    void load();
    return () => controller.abort();
  }, [csrf]);

  // run shows a failure under the field that caused it, so the message sits next to what to fix.
  const run = async (field: Field, fallback: string, task: () => Promise<string>) => {
    setBusy(true); setNote(''); setConfirm(null); setErrors((current) => ({ ...current, [field]: '' }));
    try {
      setNote(await task());
    } catch (cause) {
      setErrors((current) => ({ ...current, [field]: explain(cause, fallback) }));
    } finally {
      setBusy(false);
    }
  };

  const connect = (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    const secret = token.trim();
    // Clear the field before the request, so the token is not kept in the page after it is sent.
    setToken('');
    void run('token', 'GitHub did not accept this token. Create a new token and paste it again.', async () => {
      const value = await call<GitHubStatus>(csrf, '/token', 'POST', { token: secret });
      setStatus(value);
      return value.login ? `Connected to GitHub as ${value.login}. Next, add the repositories Factory may work in.` : 'Connected to GitHub. Next, add the repositories Factory may work in.';
    });
  };

  const disconnect = () => void run('general', 'Factory could not disconnect GitHub. Try again.', async () => {
    setStatus(await call<GitHubStatus>(csrf, '', 'DELETE'));
    onRepositoriesChanged();
    return 'GitHub is disconnected. Factory forgot the token, and queued requests for these repositories were cancelled.';
  });

  const add = (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    const value = repository.trim();
    void run('repository', 'Factory could not add that repository. Check the name, then try again.', async () => {
      const added = await call<Repository>(csrf, '/projects', 'POST', { repository: value });
      setStatus((previous) => previous && { ...previous, projects: [...previous.projects.filter((item) => item.alias !== added.alias), added] });
      setRepository('');
      onRepositoriesChanged();
      return `${added.repository} was added. It now appears in the Project list when you ask for work. The first request copies the repository, so it can take a little longer.`;
    });
  };

  const remove = (alias: string, name: string) => void run('general', 'Factory could not remove that repository. Try again.', async () => {
    setStatus(await call<GitHubStatus>(csrf, `/projects/${encodeURIComponent(alias)}`, 'DELETE'));
    onRepositoriesChanged();
    return `${name} was removed. Queued requests for it were cancelled.`;
  });

  const unavailable = missing || status?.available === false;
  if (unavailable) {
    return <section className="panel narrow github-settings" aria-labelledby="github-title">
      <p className="eyebrow">GitHub setup</p><h1 id="github-title">GitHub connection</h1>
      <p>GitHub cannot be connected from this copy of Factory. Connecting GitHub needs Factory's Docker Compose setup, which keeps the saved token safe. Ask whoever runs Factory to use that setup.</p>
    </section>;
  }

  return <section className="panel narrow github-settings" aria-labelledby="github-title">
    <p className="eyebrow">GitHub setup</p><h1 id="github-title">GitHub connection</h1>
    {!status && !loadError && <p role="status">Loading GitHub settings...</p>}
    {loadError && <p className="error" role="alert">{loadError}</p>}
    {status && !status.connected && <>
      <p>Connect GitHub so finished work opens a pull request — a proposed change someone can review and merge — in your repository.</p>
      <p className="muted">Factory needs a token: a password-like code that lets Factory act on GitHub for you.</p>
      <div className="actions"><a className="github-token-button" href={githubTokenLink()} target="_blank" rel="noopener noreferrer">Create a GitHub token</a></div>
      <ol>
        <li>Select "Create a GitHub token". GitHub opens in a new tab with the name, expiry and permissions already filled in.</li>
        <li>Choose the repositories Factory may use.</li>
        <li>Select "Generate token" and copy it right away. GitHub shows it only once.</li>
        <li>Paste it below and choose "Connect GitHub".</li>
      </ol>
      <p className="muted">To do it by hand, open <a href={tokenPage} target="_blank" rel="noreferrer">GitHub's token page</a> (it opens in a new tab), choose "Generate new token", and set Contents: Read and write, Issues: Read and write, and Pull requests: Read and write.</p>
      <form className="github-form" onSubmit={connect}>
        <label htmlFor="github-token">GitHub token</label>
        <input id="github-token" type="password" autoComplete="off" spellCheck={false} value={token} onChange={(event) => setToken(event.target.value)} placeholder="Paste the token GitHub gave you" aria-describedby="github-token-help" aria-invalid={errors.token ? true : undefined} disabled={busy}/>
        <p id="github-token-help" className="muted">{token.trim() === '' ? 'Paste the token to turn on Connect GitHub. Factory stores it encrypted and never shows it again.' : 'Factory stores the token encrypted and never shows it again.'}</p>
        {errors.token && <p className="github-field-error" role="alert">{errors.token}</p>}
        <div className="actions"><button type="submit" disabled={busy || token.trim() === ''}>Connect GitHub</button></div>
      </form>
    </>}
    {status?.connected && <>
      <p>{status.login ? <>Connected as <strong>{status.login}</strong>.</> : 'Connected to GitHub.'} Factory uses the GitHub token ending in {status.token_last_four}.</p>
      {confirm?.kind === 'disconnect' ? <div className="github-confirm" role="group" aria-label="Confirm disconnect">
        <p><strong>Disconnect GitHub?</strong> Factory forgets the token. Queued requests for these repositories will be cancelled. Requests already running are not stopped.</p>
        <div className="actions"><button type="button" className="danger" disabled={busy} onClick={disconnect}>Yes, disconnect GitHub</button><button type="button" className="secondary" disabled={busy} onClick={() => setConfirm(null)}>Keep it connected</button></div>
      </div> : <div className="actions"><button type="button" className="github-danger" disabled={busy} onClick={() => setConfirm({ kind: 'disconnect' })}>Disconnect</button></div>}

      <h2 className="github-subheading">Repositories</h2>
      <p className="muted">A repository is the GitHub folder that holds a project's files. Factory can work in each repository you add here. When you ask for work, pick it in the Project list.</p>
      {status.projects.length === 0 && <p className="muted">No repositories yet. Add one below.</p>}
      <ul className="github-repositories">
        {status.projects.map((item) => <li key={item.alias}>
          <div><strong>{item.repository}</strong><br/><span className="muted">Changes are proposed against: {item.base_branch}</span></div>
          {confirm?.kind === 'remove' && confirm.alias === item.alias
            ? <div className="github-confirm" role="group" aria-label={`Confirm removing ${item.repository}`}>
              <p>Remove {item.repository}? Queued requests for this repository will be cancelled.</p>
              <div className="actions"><button type="button" className="danger" disabled={busy} onClick={() => remove(item.alias, item.repository)}>{`Yes, remove ${item.repository}`}</button><button type="button" className="secondary" disabled={busy} onClick={() => setConfirm(null)}>Keep it</button></div>
            </div>
            : <div className="actions"><button type="button" className="github-danger" disabled={busy} onClick={() => setConfirm({ kind: 'remove', alias: item.alias, repository: item.repository })}>{`Remove ${item.repository}`}</button></div>}
        </li>)}
      </ul>
      <form className="github-form" onSubmit={add}>
        <label htmlFor="github-repository">Add a repository</label>
        <input id="github-repository" value={repository} onChange={(event) => setRepository(event.target.value)} placeholder="owner/repo" autoComplete="off" spellCheck={false} aria-describedby="github-repository-help" aria-invalid={errors.repository ? true : undefined} disabled={busy}/>
        <p id="github-repository-help" className="muted">owner/repo, for example acme/website. You can paste the GitHub link.</p>
        {errors.repository && <p className="github-field-error" role="alert">{errors.repository}</p>}
        <div className="actions"><button type="submit" disabled={busy || repository.trim() === ''}>Add</button></div>
      </form>
    </>}
    <p role="status" className="github-note">{note}</p>
    {errors.general && <p className="error" role="alert">{errors.general}</p>}
  </section>;
}

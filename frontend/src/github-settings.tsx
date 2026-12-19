import { Hint } from './hint';
import { useEffect, useState } from 'react';
import { IconButton } from './icons';
import type { FormEvent } from 'react';
import { githubTokenLink, tokenPage } from './github-token-link';
import { ProjectSetupChecks } from './project-checks';
import { useAnnounce } from './announcer';

type Repository = { alias: string; repository: string; base_branch: string };
type GitHubStatus = { available: boolean; connected: boolean; login?: string; token_last_four?: string; projects: Repository[] };
type Confirm = { kind: 'disconnect' } | { kind: 'remove'; alias: string; repository: string } | null;
type Field = 'token' | 'repository' | 'general';
type Errors = Partial<Record<Field, string>>;

const base = '/ui/api/v1/github';
const loadFailure = 'Factory could not load your GitHub settings.';
const linkBase = '/ui/api/v1/git/projects';
const folderBase = '/ui/api/v1/folder/projects';
const startingText = 'Factory is starting or busy, so GitHub cannot be checked yet. Wait a moment, then select Try again.';
// Repository errors that mean the token cannot read or change the repository, so a new token with the right permissions can fix them.
const permissionCodes = ['github_repository_not_writable', 'github_repository_not_found'];
// Repository errors that need a new token, which also includes a rejected token from the Add form.
const newTokenCodes = [...permissionCodes, 'github_token_rejected'];

// The intake card reports whether a repository's GitHub token needs replacing, and the GitHub card reports when it connects or
// disconnects so the intake card reads again. Both cards read this shared state.
type IntakeStore = { needsToken: boolean; version: number };
let intakeStore: IntakeStore = { needsToken: false, version: 0 };
const intakeListeners = new Set<(value: IntakeStore) => void>();
function updateIntakeStore(next: Partial<IntakeStore>) {
  intakeStore = { ...intakeStore, ...next };
  intakeListeners.forEach((listener) => listener(intakeStore));
}
export function reportIntakeNeedsToken(value: boolean) {
  if (intakeStore.needsToken !== value) updateIntakeStore({ needsToken: value });
}
export function notifyGitHubChanged() {
  updateIntakeStore({ needsToken: false, version: intakeStore.version + 1 });
}
export function useIntakeStore(): IntakeStore {
  const [value, setValue] = useState(intakeStore);
  useEffect(() => {
    intakeListeners.add(setValue);
    setValue(intakeStore);
    return () => { intakeListeners.delete(setValue); };
  }, []);
  return value;
}

// RequestFailure keeps the server's plain message and short code for the screen; the HTTP status never reaches the page.
class RequestFailure extends Error {
  constructor(readonly status: number, message: string, readonly code = '') { super(message); }
}

async function call<T>(csrf: string, path: string, method = 'GET', body?: Record<string, string>): Promise<T> {
  const headers: Record<string, string> = {};
  if (body) headers['Content-Type'] = 'application/json';
  if (method !== 'GET') headers['X-CSRF-Token'] = csrf;
  const response = await fetch(`${base}${path}`, { method, headers, credentials: 'same-origin', cache: 'no-store', body: body ? JSON.stringify(body) : undefined });
  const value = await response.json().catch(() => ({}));
  if (!response.ok) throw new RequestFailure(response.status, value.error?.message || '', value.error?.code || '');
  return value as T;
}

// Turns a failed request into a sentence the operator can act on.
function explain(cause: unknown, fallback: string): string {
  if (cause instanceof TypeError) return 'Could not reach Factory. Check your connection, then try again.';
  if (cause instanceof RequestFailure && cause.message) return cause.message;
  return fallback;
}

// jumpTo moves the person to the first of these fields or headings that is on the page. Fields take focus; headings only scroll into view.
export function jumpTo(...ids: string[]) {
  const target = ids.map((id) => document.getElementById(id)).find((item): item is HTMLElement => item !== null);
  if (!target) return;
  target.scrollIntoView({ block: 'center' });
  if (target instanceof HTMLInputElement || target instanceof HTMLButtonElement || target instanceof HTMLAnchorElement || target.hasAttribute('tabindex')) target.focus({ preventScroll: true });
}

// repositoryProblem says what to do when the token cannot change or see the repository; other errors keep the server's words.
function repositoryProblem(code: string | undefined, text: string): string {
  if (code === 'github_token_rejected') return 'GitHub no longer accepts the saved token. Disconnect GitHub, then connect it with a new token.';
  if (code === 'github_repository_not_writable') return "This token can't change this repository. Create a new token that allows changes, then disconnect GitHub above and paste it.";
  if (code === 'github_repository_not_found') return "Factory can't find that repository. Check the name (owner/name). If it's right, this token can't see it: create a new token that includes this repository, then disconnect and connect again.";
  return text;
}

// NewTokenLink opens GitHub's token form with Factory's permissions already chosen. It opens in a new tab.
export function NewTokenLink({ label, id }: { label: string; id?: string }) {
  return <a id={id} className="github-token-button" href={githubTokenLink()} target="_blank" rel="noopener noreferrer">{label}</a>;
}

// OtherWays names the project paths that need no GitHub. The link and folder cards hide themselves when the
// Controller answers 404 or 503 (or the link feature is not available), so the same reads decide which buttons show.
// A button shows only when its target heading is on the page, and a click that finds no target hides it.
export function OtherWays() {
  const [shown, setShown] = useState<{ link: boolean; folder: boolean }>();
  useEffect(() => {
    const controller = new AbortController();
    const probe = async (url: string, target: string, ready: (value: { available?: boolean }) => boolean) => {
      try {
        const response = await fetch(url, { credentials: 'same-origin', cache: 'no-store', signal: controller.signal });
        if (!response.ok) return false;
        return ready(await response.json().catch(() => ({}))) && document.getElementById(target) !== null;
      } catch {
        return false;
      }
    };
    void Promise.all([probe(linkBase, 'git-link-title', (value) => value.available === true), probe(folderBase, 'folder-title', () => true)])
      .then(([link, folder]) => { if (!controller.signal.aborted) setShown({ link, folder }); });
    return () => controller.abort();
  }, []);
  const open = (target: string, key: 'link' | 'folder') => {
    if (document.getElementById(target)) { jumpTo(target); return; }
    setShown((current) => current && { ...current, [key]: false });
  };
  if (!shown || (!shown.link && !shown.folder)) return null;
  return <div className="github-other-ways">
    <p>You can still work on code without GitHub:</p>
    <div className="actions">
      {shown.link && <button type="button" className="secondary" onClick={() => open('git-link-title', 'link')}>Paste a public link</button>}
      {shown.folder && <button type="button" className="secondary" onClick={() => open('folder-title', 'folder')}>Use your projects folder</button>}
    </div>
  </div>;
}

// GitHubSettings lets the operator connect a GitHub token and choose the
// repositories that finished work may open pull requests in.
export function GitHubSettings({ csrf, onRepositoriesChanged }: { csrf: string; onRepositoriesChanged: () => void }) {
  const [status, setStatus] = useState<GitHubStatus>();
  const [missing, setMissing] = useState(false);
  const [starting, setStarting] = useState(false);
  const [attempt, setAttempt] = useState(0);
  const [loadError, setLoadError] = useState('');
  const [token, setToken] = useState('');
  const [repository, setRepository] = useState('');
  const [confirm, setConfirm] = useState<Confirm>(null);
  const [busy, setBusy] = useState(false);
  const [note, setNote] = useState('');
  // The repository just added, so its check choice can be offered before its first request.
  const [checksFor, setChecksFor] = useState('');
  const [errors, setErrors] = useState<Errors>({});
  const [codes, setCodes] = useState<Partial<Record<Field, string>>>({});
  const rejected = codes.token === 'github_token_rejected';
  const intakeNeedsTokenNow = useIntakeStore().needsToken;

  useEffect(() => {
    const controller = new AbortController();
    setMissing(false); setStarting(false); setLoadError('');
    const load = async () => {
      try {
        const response = await fetch(base, { credentials: 'same-origin', cache: 'no-store', signal: controller.signal });
        // A proxy that hides the connection answers 404. The Controller answers 503 github_unavailable when it has no GitHub setup;
        // any other 503 (start-up or a busy moment) means try again, not that GitHub is missing.
        if (response.status === 404) { setMissing(true); return; }
        if (response.status === 503) {
          const value = await response.json().catch(() => ({}));
          if (!controller.signal.aborted) {
            if (value.error?.code === 'github_unavailable') setMissing(true);
            else setStarting(true);
          }
          return;
        }
        if (!response.ok) throw new RequestFailure(response.status, loadFailure);
        const value: GitHubStatus = await response.json();
        if (!controller.signal.aborted) setStatus(value);
      } catch (cause) {
        if (!controller.signal.aborted) setLoadError(explain(cause, loadFailure));
      }
    };
    void load();
    return () => controller.abort();
  }, [csrf, attempt]);

  useEffect(() => {
    const target = window.location.hash.split('/')[2];
    if (!target || !(status || missing || starting || loadError)) return;
    jumpTo(target, 'github-title');
  }, [status, missing, starting, loadError]);

  // run shows a failure under the field that caused it, so the message sits next to what to fix.
  const run = async (field: Field, fallback: string, task: () => Promise<string>) => {
    setBusy(true); setNote(''); setConfirm(null); setErrors((current) => ({ ...current, [field]: '' })); setCodes((current) => ({ ...current, [field]: '' }));
    try {
      setNote(await task());
    } catch (cause) {
      setErrors((current) => ({ ...current, [field]: explain(cause, fallback) }));
      setCodes((current) => ({ ...current, [field]: cause instanceof RequestFailure ? cause.code : '' }));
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
      notifyGitHubChanged();
      return value.login ? `Connected to GitHub as ${value.login}. Next, add the repositories Factory may work in.` : 'Connected to GitHub. Next, add the repositories Factory may work in.';
    });
  };

  const disconnect = () => void run('general', 'Factory could not disconnect GitHub. Try again.', async () => {
    setStatus(await call<GitHubStatus>(csrf, '', 'DELETE'));
    notifyGitHubChanged();
    onRepositoriesChanged();
    return 'GitHub is disconnected. Factory forgot the token, and queued requests for these projects were cancelled.';
  });

  const add = (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    const value = repository.trim();
    void run('repository', 'Factory could not add that repository. Check the name, then try again.', async () => {
      const added = await call<Repository>(csrf, '/projects', 'POST', { repository: value });
      setStatus((previous) => previous && { ...previous, projects: [...previous.projects.filter((item) => item.alias !== added.alias), added] });
      setRepository('');
      setChecksFor(added.alias);
      onRepositoriesChanged();
      return `${added.repository} was added. It now appears in the Project list when you ask for work. The first request copies the project, so it can take a little longer.`;
    });
  };

  const remove = (alias: string, name: string) => void run('general', 'Factory could not remove that repository. Try again.', async () => {
    setStatus(await call<GitHubStatus>(csrf, `/projects/${encodeURIComponent(alias)}`, 'DELETE'));
    onRepositoriesChanged();
    return `${name} was removed. Queued requests for it were cancelled.`;
  });

  useAnnounce(starting && startingText, 'assertive');
  useAnnounce(!status && !loadError && !starting && !missing && 'Loading GitHub settings', 'polite', 1000);
  useAnnounce(loadError, 'assertive');
  useAnnounce(note);
  useAnnounce(errors.token, 'assertive');
  useAnnounce(errors.repository && repositoryProblem(codes.repository, errors.repository), 'assertive');
  useAnnounce(errors.general, 'assertive');
  if (missing || status?.available === false) {
    return <section className="panel narrow github-settings" aria-labelledby="github-title">
      <p className="eyebrow">GitHub setup</p><h2 id="github-title" tabIndex={-1}>GitHub connection</h2>
      <p>This copy of Factory was started without GitHub support. Start Factory with the desktop launcher, or ask the person who set it up to turn on GitHub.</p>
      <OtherWays/>
    </section>;
  }

  if (starting) {
    return <section className="panel narrow github-settings" aria-labelledby="github-title">
      <p className="eyebrow">GitHub setup</p><h2 id="github-title" tabIndex={-1}>GitHub connection</h2>
      <p data-message="note">{startingText}</p>
      <div className="actions"><button type="button" onClick={() => setAttempt((current) => current + 1)}>Try again</button></div>
    </section>;
  }

  return <section id="github-connection" className="panel narrow github-settings" aria-labelledby="github-title">
    <p className="eyebrow">GitHub setup</p><h2 id="github-title" tabIndex={-1}>GitHub connection</h2>
    {!status && !loadError && <p data-message="note">Loading GitHub settings...</p>}
    {loadError && <>
      <p className="github-field-error" data-message="error">{loadError}</p>
      <div className="actions"><button type="button" onClick={() => setAttempt((current) => current + 1)}>Try again</button></div>
    </>}
    {status && !status.connected && <>
      {!rejected && <>
      <p>Connect GitHub so finished work opens a pull request — a proposed change someone can review and merge — in your repository.</p>
      <p className="muted">Factory needs a token: a password-like code that lets Factory act on GitHub for you.</p>
      <div className="actions"><a className="github-token-button" href={githubTokenLink()} target="_blank" rel="noopener noreferrer">Create a GitHub token</a></div>
      <ol>
        <li>Select "Create a GitHub token". GitHub opens in a new tab with the name, expiry and permissions already filled in.</li>
        <li>Choose the repositories Factory may use.</li>
        <li>Select "Generate token" and copy it right away. GitHub shows it only once.</li>
        <li>Paste it below and select "Connect GitHub".</li>
      </ol>
      <p className="muted">To do it by hand, open <a href={tokenPage} target="_blank" rel="noreferrer">GitHub's token page</a> (it opens in a new tab), choose "Generate new token", and set Contents: Read and write, Issues: Read and write, and Pull requests: Read and write.</p>
      </>}
      <form className="github-form" onSubmit={connect}>
        {errors.token && <p className="github-field-error" id="github-token-error" data-message="error">{errors.token}</p>}
        {rejected && <div className="actions"><NewTokenLink label="Create a new GitHub token"/></div>}
        <label htmlFor="github-token">GitHub token</label>
        <input id="github-token" type="password" autoComplete="off" spellCheck={false} value={token} onChange={(event) => setToken(event.target.value)} placeholder="Paste the token GitHub gave you" aria-describedby={errors.token ? 'github-token-help github-token-error' : 'github-token-help'} aria-invalid={errors.token ? true : undefined} disabled={busy}/>
        <p id="github-token-help" className="muted">{rejected ? 'Paste your new token, then select Connect GitHub.' : token.trim() === '' ? 'Paste the token, then select Connect GitHub.' : 'Factory stores the token encrypted and never shows it again.'}</p>
        <div className="actions"><button type="submit" disabled={busy || token.trim() === ''}>Connect GitHub</button></div>
      </form>
    </>}
    {status?.connected && <>
      <p>{status.login ? <>Connected as <strong>{status.login}</strong>.</> : 'Connected to GitHub.'} Factory uses the GitHub token ending in {status.token_last_four}.</p>
      {confirm?.kind === 'disconnect' ? <div className="github-confirm" role="group" aria-label="Confirm disconnect">
        <p><strong>Disconnect GitHub?</strong> Factory forgets the token. Queued requests for these projects will be cancelled. Requests already running are not stopped.</p>
        <div className="actions"><button type="button" className="danger" disabled={busy} onClick={disconnect}>Yes, disconnect GitHub</button><button type="button" className="secondary" disabled={busy} onClick={() => setConfirm(null)}>Keep it connected</button></div>
      </div> : <>
        {intakeNeedsTokenNow && <p className="github-field-error">GitHub needs a new token (the key Factory uses to reach GitHub). Create one, then disconnect and paste it.</p>}
        <div className="actions">{intakeNeedsTokenNow && <NewTokenLink id="github-new-token" label="Create a new GitHub token"/>}<button id="github-disconnect" type="button" className="github-danger" disabled={busy} onClick={() => setConfirm({ kind: 'disconnect' })}>Disconnect</button></div>
      </>}

      <h2 className="github-subheading">Repositories</h2>

      {status.projects.length === 0 && <p className="muted">No repositories yet. Add one below.</p>}
      <ul className="github-repositories">
        {status.projects.map((item) => <li key={item.alias}>
          <div><strong>{item.repository}</strong><br/><span className="muted">Changes are proposed against: {item.base_branch}</span></div>
          {confirm?.kind === 'remove' && confirm.alias === item.alias
            ? <div className="github-confirm" role="group" aria-label={`Confirm removing ${item.repository}`}>
              <p>Remove {item.repository}? Queued requests for this project will be cancelled.</p>
              <div className="actions"><button type="button" className="danger" disabled={busy} onClick={() => remove(item.alias, item.repository)}>{`Yes, remove ${item.repository}`}</button><button type="button" className="secondary" disabled={busy} onClick={() => setConfirm(null)}>Keep it</button></div>
            </div>
            : <div className="actions"><IconButton icon="trash" className="danger-icon" label={`Remove ${item.repository}`} disabled={busy} onClick={() => setConfirm({ kind: 'remove', alias: item.alias, repository: item.repository })} /></div>}
        </li>)}
      </ul>
      <form className="github-form" onSubmit={add}>
        <div className="label-hint"><label htmlFor="github-repository">Add a repository</label><Hint id="github-repository-help" label="Repository format">Use owner/repo, for example acme/website, or paste the GitHub link.</Hint></div>
        <input id="github-repository" value={repository} onChange={(event) => setRepository(event.target.value)} placeholder="owner/repo" autoComplete="off" spellCheck={false} aria-describedby={errors.repository ? 'github-repository-help github-repository-error' : 'github-repository-help'} aria-invalid={errors.repository ? true : undefined} disabled={busy}/>

        {errors.repository && <p className="github-field-error" id="github-repository-error" data-message="error">{repositoryProblem(codes.repository, errors.repository)}</p>}
        {newTokenCodes.includes(codes.repository ?? '') && <div className="github-help">
          <div className="actions"><NewTokenLink label="Create a new GitHub token"/></div>
          {permissionCodes.includes(codes.repository ?? '') && <small className="muted">Allow changing files and opening pull requests.</small>}
        </div>}
        <div className="actions"><button type="submit" className={newTokenCodes.includes(codes.repository ?? '') ? 'secondary' : undefined} disabled={busy || repository.trim() === ''} aria-describedby={repository.trim() === '' ? 'github-add-help' : undefined}>Add</button></div>
        {repository.trim() === '' && <p id="github-add-help" className="muted">Enter a repository name to add it.</p>}
      </form>
    </>}
    {checksFor && <ProjectSetupChecks key={checksFor} project={checksFor} csrf={csrf} onDone={() => setChecksFor('')}/>}
    <p data-message="note" className="github-note">{note}</p>
    {errors.general && <p className="error" data-message="error">{errors.general}</p>}
  </section>;
}

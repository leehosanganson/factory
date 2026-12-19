import { useChangeRequest } from './change-request';
import { IconButton } from './icons';
import { useEffect, useState } from 'react';
import type { FormEvent } from 'react';
import { ProjectSetupChecks } from './project-checks';
import { useAnnounce } from './announcer';

type LinkProject = { alias: string; url: string; added_at?: string };
type LinkStatus = { available: boolean; projects: LinkProject[] };
type Errors = { link?: string; general?: string };

const base = '/ui/api/v1/git/projects';
const loadFailure = 'Factory could not load your link projects. Refresh the page to try again.';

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

function explain(cause: unknown, fallback: string): string {
  if (cause instanceof TypeError) return 'Could not reach Factory. Check your connection, then try again.';
  if (cause instanceof RequestFailure && cause.message) return cause.message;
  return fallback;
}

// GitLinkSettings lets the operator add a public repository by pasting its
// https link. Work on it comes back as a download, not a pull request.
export function GitLinkSettings({ csrf, onProjectsChanged }: { csrf: string; onProjectsChanged: () => void }) {
  const cr = useChangeRequest();
  const [status, setStatus] = useState<LinkStatus>();
  const [hidden, setHidden] = useState(false);
  const [loadError, setLoadError] = useState('');
  const [link, setLink] = useState('');
  const [confirm, setConfirm] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const [note, setNote] = useState('');
  const [errors, setErrors] = useState<Errors>({});
  // The link project just added, so its check choice can be offered before its first request.
  const [checksFor, setChecksFor] = useState('');

  useEffect(() => {
    const controller = new AbortController();
    const load = async () => {
      try {
        const response = await fetch(base, { credentials: 'same-origin', cache: 'no-store', signal: controller.signal });
        // Without the Compose setup, or without a remote Worker, the card is not offered.
        if (response.status === 404 || response.status === 503) { setHidden(true); return; }
        if (!response.ok) throw new RequestFailure(response.status, loadFailure);
        const value: LinkStatus = await response.json();
        if (!value.available) { setHidden(true); return; }
        if (!controller.signal.aborted) setStatus(value);
      } catch (cause) {
        if (!controller.signal.aborted) setLoadError(explain(cause, loadFailure));
      }
    };
    void load();
    return () => controller.abort();
  }, [csrf]);

  const run = async (field: keyof Errors, fallback: string, task: () => Promise<string>) => {
    setBusy(true); setNote(''); setConfirm(null); setErrors((current) => ({ ...current, [field]: '' }));
    try {
      setNote(await task());
    } catch (cause) {
      setErrors((current) => ({ ...current, [field]: explain(cause, fallback) }));
    } finally {
      setBusy(false);
    }
  };

  const add = (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    const value = link.trim();
    void run('link', 'Factory could not copy that link. Check that it is a public https link to a code project (a Git repository), then try again.', async () => {
      const added = await call<LinkProject>(csrf, '', 'POST', { url: value });
      setStatus((previous) => previous && { ...previous, projects: [...previous.projects.filter((item) => item.alias !== added.alias), added] });
      setLink('');
      setChecksFor(added.alias);
      onProjectsChanged();
      return `${added.alias} was added. The first request for it can take a little longer while Factory copies the project.`;
    });
  };

  const remove = (alias: string) => void run('general', 'Factory could not remove that link. Try again.', async () => {
    setStatus(await call<LinkStatus>(csrf, `/${encodeURIComponent(alias)}`, 'DELETE'));
    onProjectsChanged();
    return `${alias} was removed. Queued requests for it were cancelled.`;
  });

  useAnnounce(!status && !loadError && !hidden && 'Loading link projects', 'polite', 1000);
  useAnnounce(loadError, 'assertive');
  useAnnounce(note);
  useAnnounce(errors.link, 'assertive');
  useAnnounce(errors.general, 'assertive');
  if (hidden) return null;

  return <section className="panel narrow github-settings" aria-labelledby="git-link-title">
    <p className="eyebrow">Your code</p><h2 id="git-link-title">Add a project from a link</h2>
    <p>Paste the link to a public code project (a Git repository), for example from GitLab. Factory copies it and works on the copy. Finished work comes back as a download (.zip), not a {cr.noun} (a proposed change for review).</p>
    {!status && !loadError && <p data-message="note">Loading link projects...</p>}
    {loadError && <p className="error" data-message="error">{loadError}</p>}
    {status && <>
      <h2 className="github-subheading">Link projects</h2>
      {status.projects.length === 0 && <p className="muted">No link projects yet. Add one below.</p>}
      <ul className="github-repositories">
        {status.projects.map((item) => <li key={item.alias}>
          <div><strong>{item.alias}</strong><br/><span className="muted">{item.url}</span><br/><span className="muted">Download only (no {cr.noun})</span></div>
          {confirm === item.alias
            ? <div className="github-confirm" role="group" aria-label={`Confirm removing ${item.alias}`}>
              <p>Remove {item.alias}? Queued requests for it will be cancelled.</p>
              <div className="actions"><button type="button" className="danger" disabled={busy} onClick={() => remove(item.alias)}>{`Yes, remove ${item.alias}`}</button><button type="button" className="secondary" disabled={busy} onClick={() => setConfirm(null)}>Keep it</button></div>
            </div>
            : <div className="actions"><IconButton icon="trash" className="danger-icon" label={`Remove ${item.alias}`} disabled={busy} onClick={() => setConfirm(item.alias)} /></div>}
        </li>)}
      </ul>
      <form className="github-form git-link-form" onSubmit={add}>
        <label htmlFor="git-link-url">Public link</label>
        <input id="git-link-url" type="url" value={link} onChange={(event) => setLink(event.target.value)} placeholder="https://gitlab.com/group/project" autoComplete="off" spellCheck={false} aria-describedby={errors.link ? 'git-link-help git-link-error' : 'git-link-help'} aria-invalid={errors.link ? true : undefined} disabled={busy}/>
        <p id="git-link-help" className="muted">Use a link that starts with https:// and opens without signing in.</p>
        {errors.link && <p className="github-field-error" id="git-link-error" data-message="error">{errors.link}</p>}
        <div className="actions"><button type="submit" disabled={busy || link.trim() === ''} aria-describedby={!busy && link.trim() === '' ? 'git-link-add-reason' : undefined}>Add link</button>{!busy && link.trim() === '' && <p className="muted disabled-reason" id="git-link-add-reason">Enter a public https:// link to add it.</p>}</div>
      </form>
    </>}
    {checksFor && <ProjectSetupChecks key={checksFor} project={checksFor} csrf={csrf} onDone={() => setChecksFor('')}/>}
    <p data-message="note" className="github-note">{note}</p>
    {errors.general && <p className="error" data-message="error">{errors.general}</p>}
  </section>;
}

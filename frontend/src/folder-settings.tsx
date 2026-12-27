import { Breakable, ListError } from './page';
import { Hint } from './hint';
import { useEffect, useState } from 'react';
import { IconButton } from './icons';
import type { FormEvent } from 'react';
import { ProjectSetupChecks } from './project-checks';
import { useAnnounce } from './announcer';

type FolderProject = { name: string; versioned: boolean; state: string; reason: string };
export type FolderView = { path: string; available: boolean; projects: FolderProject[]; truncated: boolean; refresh_pending: boolean; message?: string };
type FolderAction = { id: string; status: string; message: string };

const base = '/ui/api/v1/folder/projects';
const loadFailure = 'Factory could not load your projects folder. Check your connection.';
// folderStateWords says a folder's state, here and in the list of projects under Settings › Code.
export const folderStateWords = (state: string) => stateWords[state] || 'Not available';
const stateWords: Record<string, string> = {
  ready: 'Ready',
  needs_version_control: 'Not tracking changes yet',
  too_large: 'Too large',
  rename: 'Rename this folder',
  unsupported: 'Not available',
  secrets_tracked: 'Secrets to remove',
  unsafe_git_config: 'Unsafe settings to remove',
};

// RequestFailure keeps the server's plain message for the screen; the HTTP status never reaches the page.
class RequestFailure extends Error {
  constructor(readonly status: number, message: string) { super(message); }
}

async function call<T>(csrf: string, path: string, method = 'GET', body?: Record<string, string>): Promise<T> {
  const headers: Record<string, string> = {};
  if (body) headers['Content-Type'] = 'application/json';
  if (method !== 'GET') headers['X-CSRF-Token'] = csrf;
  const response = await fetch(`${path}`, { method, headers, credentials: 'same-origin', cache: 'no-store', body: body ? JSON.stringify(body) : undefined });
  const value = await response.json().catch(() => ({}));
  if (!response.ok) throw new RequestFailure(response.status, value.error?.message || '');
  return value as T;
}

export function explain(cause: unknown, fallback: string): string {
  if (cause instanceof TypeError) return 'Could not reach Factory. Check your connection, then try again.';
  if (cause instanceof RequestFailure && cause.message) return cause.message;
  return fallback;
}

// waitForAction polls a queued Worker action until it finishes, so the screen can say what happened.
export async function waitForAction(csrf: string, action: FolderAction): Promise<FolderAction> {
  let current = action;
  for (let attempt = 0; attempt < 60 && (current.status === 'queued' || current.status === 'running'); attempt += 1) {
    await new Promise((resolve) => setTimeout(resolve, 1000));
    current = await call<FolderAction>(csrf, `/ui/api/v1/folder/actions/${encodeURIComponent(action.id)}`);
  }
  return current;
}

// runFolderResultAction applies or undoes a folder job's result, then waits for the Worker to finish.
export async function runFolderResultAction(csrf: string, project: string, kind: 'apply' | 'undo', jobID: string): Promise<FolderAction> {
  const action = await call<FolderAction>(csrf, `${base}/${encodeURIComponent(project)}/${kind}`, 'POST', { job_id: jobID });
  return waitForAction(csrf, action);
}

// FolderSettings shows the projects folder Factory manages. Each project says
// in plain words whether it is ready, needs version control, or must be fixed.
export function FolderSettings({ csrf, onProjectsChanged }: { csrf: string; onProjectsChanged: () => void }) {
  const [view, setView] = useState<FolderView>();
  const [hidden, setHidden] = useState(false);
  const [loadError, setLoadError] = useState('');
  const [name, setName] = useState('');
  const [busy, setBusy] = useState(false);
  const [note, setNote] = useState('');
  const [error, setError] = useState('');
  const [reload, setReload] = useState(0);
  // The project just added or set up, so its check choice can be offered before its first request.
  const [checksFor, setChecksFor] = useState('');

  useEffect(() => {
    const controller = new AbortController();
    setLoadError('');
    const load = async () => {
      try {
        const response = await fetch(base, { credentials: 'same-origin', cache: 'no-store', signal: controller.signal });
        // Without the Compose setup or a Worker with the folder mounted, the card is not offered.
        if (response.status === 404 || response.status === 503) { setHidden(true); return; }
        if (!response.ok) throw new Error(loadFailure);
        const value: FolderView = await response.json();
        if (!controller.signal.aborted) setView(value);
      } catch {
        if (!controller.signal.aborted) setLoadError(loadFailure);
      }
    };
    void load();
    return () => controller.abort();
  }, [csrf, reload]);

  const run = async (task: () => Promise<FolderAction>, added = '') => {
    setBusy(true); setNote(''); setError('');
    try {
      const finished = await waitForAction(csrf, await task());
      if (finished.status === 'done') {
        setNote(finished.message);
        if (added) setChecksFor(added);
      } else setError(finished.message || 'Factory could not finish that. Check the project, then try again.');
      setReload((value) => value + 1);
      onProjectsChanged();
    } catch (cause) {
      setError(explain(cause, 'Factory could not start that. Try again.'));
    } finally {
      setBusy(false);
    }
  };

  const create = (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    const value = name.trim();
    void run(async () => {
      const action = await call<FolderAction>(csrf, `${base}/new`, 'POST', { name: value });
      setName('');
      return action;
    }, value);
  };

  const setUp = (project: string) => void run(() => call<FolderAction>(csrf, `${base}/${encodeURIComponent(project)}/setup`, 'POST', {}), project);

  const refresh = () => void run(async () => {
    await call<unknown>(csrf, `${base}/refresh`, 'POST', {});
    return { id: '', status: 'done', message: 'The projects folder was checked again.' };
  });

  useAnnounce(!view && !loadError && !hidden && 'Loading your projects folder', 'polite', 1000);
  useAnnounce(loadError, 'assertive');
  useAnnounce(note);
  useAnnounce(error, 'assertive');
  return <section className="panel narrow github-settings" aria-labelledby="settings-title">
    {loadError && <ListError message={loadError} retry={() => setReload(value => value + 1)}/>}
    <p>Each folder on your server holds a project or notes. Project changes wait for approval.</p>
    {view?.path && <p className="folder-path"><span>Projects folder: <code>{view.path}</code></span> <IconButton icon="copy" label="Copy" onClick={() => void navigator.clipboard.writeText(view.path).then(() => setNote('Copied the folder path.'), () => setError('Could not copy the path. Select it and copy it by hand.'))} /></p>}
    {hidden && <p>The projects folder is not available on this server.</p>}
    {!hidden && !view && !loadError && <p data-message="note">Loading your projects folder...</p>}
    {view && !view.available && <p className="muted">{view.message || 'Your projects folder is not available yet. Check that Factory was started with its projects folder, then refresh this page.'}</p>}
    {view?.available && <>
      {view.refresh_pending && <p className="muted" data-message="note">Checking the folder again...</p>}
      {view.truncated && <p className="muted">There are more folders than Factory shows. Remove some to see the rest.</p>}
      {view.projects.length === 0 && <p className="muted">No projects yet. Create an empty project below, or add one to the folder yourself.</p>}
      <ul className="github-repositories" aria-label="Projects in your folder">
        {view.projects.filter(project => project.state !== 'ready' || project.reason).map((project) => <li key={project.name}>
          <strong title={project.name}><Breakable name={project.name}/></strong><span className="folder-state">{folderStateWords(project.state)}</span>{project.reason && <span className="folder-reason">{project.reason}</span>}
          {project.state === 'needs_version_control' && <div className="actions"><button type="button" className="secondary" disabled={busy} aria-label={`Set up ${project.name} to track changes`} onClick={() => setUp(project.name)}>Set up</button></div>}
        </li>)}
      </ul>
      <form className="github-form" onSubmit={create}>
        <div className="label-hint"><label htmlFor="folder-new-name">Name for a new empty project</label><Hint label="Project name rules" id="folder-name-help">Use lowercase letters, numbers and dashes, up to 39 characters.</Hint></div>
        <input id="folder-new-name" aria-describedby="folder-name-help" type="text" value={name} onChange={(event) => setName(event.target.value)} placeholder="my-notes" autoComplete="off" spellCheck={false} disabled={busy}/>

        <div className="actions"><button type="submit" disabled={busy || name.trim() === ''}>Create empty project</button><button type="button" className="secondary" disabled={busy} onClick={refresh}>Check the folder again</button></div>
      </form>
    </>}
    {checksFor && <ProjectSetupChecks key={checksFor} project={checksFor} csrf={csrf} onDone={() => setChecksFor('')}/>}
    <p data-message="note" className="github-note">{note}</p>
    {error && <p className="error" data-message="error">{error}</p>}
  </section>;
}

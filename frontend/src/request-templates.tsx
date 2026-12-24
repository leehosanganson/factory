import { Select } from './select';
import { useContext, useEffect, useRef, useState } from 'react';
import { Icon, IconButton } from './icons';
import type { FormEvent, RefObject } from 'react';
import { agentLabel, AgentField, type AgentChoice } from './agent-field';
import { FolderName, FolderNames, useFolderLabel } from './folder-names';
import { confirmLayer, MenuButton, Sheet } from './layer';
import { useAnnounce } from './announcer';
import { notify, sameSession } from './actions';
import { ListError, LoadingRows } from './page';
import { shorten } from './recent-requests';
import { Face } from './face';

// RequestTemplate is saved request wording for one project. can_edit is true for its creator and for operators.
export type RequestTemplate = { id: string; project: string; name: string; task: string; agent: string; can_edit: boolean; created_by?: string; created_at: string; updated_at: string };

const base = '/ui/api/v1/templates';
const changedEvent = 'factory:request-templates-changed';
const loadFailure = 'Factory could not load your saved requests. Try again in a moment.';
const saveFailure = 'Factory could not save this saved request. Try again.';

// RequestFailure keeps the server's plain message for the screen.
class RequestFailure extends Error {
  constructor(readonly status: number, message: string) { super(message); }
}

async function call<T>(csrf: string, path: string, method = 'GET', body?: unknown): Promise<T> {
  const headers: Record<string, string> = {};
  if (body !== undefined) headers['Content-Type'] = 'application/json';
  if (method !== 'GET') headers['X-CSRF-Token'] = csrf;
  const response = await fetch(`${base}${path}`, { method, headers, credentials: 'same-origin', cache: 'no-store', body: body === undefined ? undefined : JSON.stringify(body) });
  if (method === 'DELETE' && response.ok) return undefined as T;
  const value = await response.json().catch(() => ({}));
  if (!response.ok) throw new RequestFailure(response.status, value.error?.message || '');
  return value as T;
}

// announceTemplatesChanged tells every mounted template list to read the server again.
export function announceTemplatesChanged() {
  window.dispatchEvent(new Event(changedEvent));
}

// useRequestTemplates reads every template this person can see and refreshes when one changes.
export function useRequestTemplates(): { templates?: RequestTemplate[]; failed: boolean; pending: boolean; retry: () => void } {
  const [templates, setTemplates] = useState<RequestTemplate[]>();
  const [failed, setFailed] = useState(false);
  const [attempt, setAttempt] = useState(0);
  const [pending, setPending] = useState(false);
  useEffect(() => {
    let active = true;
    const load = () => {
      setPending(true);
      call<{ templates: RequestTemplate[] }>('', '')
        .then((value) => { if (active) { setTemplates(value.templates ?? []); setFailed(false); } })
        .catch((error) => {
          if (!active) return;
          // A missing collection means this server does not offer saved requests.
          setFailed(!(error instanceof RequestFailure && error.status === 404));
        })
        .finally(() => { if (active) setPending(false); });
    };
    load();
    window.addEventListener(changedEvent, load);
    return () => { active = false; window.removeEventListener(changedEvent, load); };
  }, [attempt]);
  return { templates, failed, pending, retry: () => setAttempt((value) => value + 1) };
}

function formProject(form: HTMLFormElement): string {
  // namedItem also matches the picker's button ID, not just the submitted field.
  const field = form.querySelector('[name="repository"]');
  return field instanceof HTMLInputElement || field instanceof HTMLSelectElement ? field.value : '';
}

// setTextareaValue changes a textarea the way a person typing would, so React-controlled fields see the change.
function setTextareaValue(field: HTMLTextAreaElement, value: string) {
  const setter = Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value')?.set;
  setter?.call(field, value);
  field.dispatchEvent(new Event('input', { bubbles: true }));
}

// useFormProject follows the project chosen in the form that holds the anchor element.
export function useFormProject(anchor: RefObject<HTMLElement | null>): string {
  const [project, setProject] = useState('');
  useEffect(() => {
    const form = anchor.current?.closest('form');
    if (!form) return;
    const read = () => setProject(formProject(form));
    read();
    // A reset form restores its project after this event, so read once more afterwards.
    const readAfterReset = () => window.setTimeout(read, 0);
    form.addEventListener('change', read);
    form.addEventListener('input', read);
    form.addEventListener('reset', readAfterReset);
    return () => {
      form.removeEventListener('change', read);
      form.removeEventListener('input', read);
      form.removeEventListener('reset', readAfterReset);
    };
  }, [anchor]);
  return project;
}

// StartFromTemplate is a select placed inside a request form. It shows only when the
// form's project has saved requests. Picking one fills the task and, when the template
// names an agent the form offers, the agent. The person can still edit both before queueing.
export function StartFromTemplate({ id }: { id: string }) {
  const { templates } = useRequestTemplates();
  const anchor = useRef<HTMLDivElement | null>(null);
  const project = useFormProject(anchor);

  const choices = (templates ?? []).filter((template) => template.project === project);
  const fill = (template: RequestTemplate) => {
    const form = anchor.current?.closest('form');
    if (!form) return;
    const task = form.elements.namedItem('task');
    if (task instanceof HTMLTextAreaElement) {
      setTextareaValue(task, template.task);
      task.focus();
    }
    const agent = form.querySelector('select[name="agent"]');
    if (template.agent && agent instanceof HTMLSelectElement && [...agent.options].some((option) => option.value === template.agent)) {
      agent.value = template.agent;
      agent.dispatchEvent(new Event('change', { bubbles: true }));
    }
  };

  // The picker is not rendered until the project has saved requests, so no hidden control is left behind.
  return <div className="template-start" ref={anchor}>
    {choices.length > 0 && <>
      <label htmlFor={id}>Start from a saved request</label>
      <Select listboxLabel="Start from a saved request" id={id} value="" onChange={(event) => {
        const picked = choices.find((template) => template.id === event.currentTarget.value);
        if (picked) fill(picked);
      }}>
        <option value="">Choose a saved request</option>
        {choices.map((template) => <option key={template.id} value={template.id}>{template.name}</option>)}
      </Select>
      <span className="muted" id={`${id}-hint`}>Fills in the request. You can still change it before you send it.</span>
    </>}
  </div>;
}

// SaveAsTemplate turns a finished request's first task into a saved request for its project. The ticket's More menu opens it.
export function SaveAsTemplate({ csrf, project, task, agent, agents, admin, onClose }: { csrf: string; project: string; task: string; agent: string; agents?: AgentChoice[]; admin: boolean; onClose: () => void }) {
  const folderLabel = useFolderLabel();
  const field = useRef<HTMLInputElement>(null);
  const [name, setName] = useState('');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  // An agent this server no longer offers is not kept, so the save still goes through with any available agent.
  const keptAgent = agents?.some((choice) => choice.name === agent) ? agent : '';
  useEffect(() => { field.current?.focus(); }, []);

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const trimmed = name.trim();
    if (!trimmed || busy) return;
    const signedIn = sameSession();
    setBusy(true);
    setError('');
    try {
      await call(csrf, '', 'POST', { project, name: trimmed, task, agent: keptAgent });
      if (!signedIn()) return;
      announceTemplatesChanged();
      notify(`Saved as “${trimmed}”. Find it on ${admin ? 'Tasks and schedules' : 'Requests'}.`);
      onClose();
    } catch (failure) {
      setError(failure instanceof RequestFailure && failure.message ? failure.message : saveFailure);
      setBusy(false);
    }
  }

  useAnnounce(error, 'assertive');
  return <form className="save-template template-form" aria-label="Save for reuse" onSubmit={(event) => void submit(event)}>
    <label htmlFor="save-template-name">Name for this saved request</label>
    <input ref={field} id="save-template-name" maxLength={80} required autoComplete="off" value={name} onChange={(event) => setName(event.target.value)} aria-describedby="save-template-help"/>
    <p className="muted" id="save-template-help">Everyone on {folderLabel(project).text} can use it.</p>
    {error && <p className="error" data-message="error">{error}</p>}
    <div className="actions">
      <button type="submit" disabled={busy || !name.trim()} aria-describedby={!busy && !name.trim() ? 'save-template-reason' : undefined}>{busy ? 'Saving…' : 'Save'}</button>
      {!busy && !name.trim() && <span className="visually-hidden" id="save-template-reason">Enter a name to save it.</span>}
      <button type="button" className="secondary" disabled={busy} onClick={onClose}>Cancel</button>
    </div>
  </form>;
}

type Editing = { id: string; mode: 'rename' | 'edit' };

// RequestTemplatesPanel lists saved requests per project. Only the creator and operators see the change buttons.
export function RequestTemplatesPanel({ csrf, repositories, agents }: { csrf: string; repositories?: string[]; agents?: AgentChoice[] }) {
  const { templates, failed, pending, retry } = useRequestTemplates();
  const [editing, setEditing] = useState<Editing | null>(null);
  const [name, setName] = useState('');
  const [task, setTask] = useState('');
  const [agent, setAgent] = useState('');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const [notice, setNotice] = useState('');

  const folderName = useContext(FolderNames);
  const projects = [...new Set([...(repositories ?? []), ...(templates ?? []).map((template) => template.project)])];

  function startEditing(template: RequestTemplate, mode: Editing['mode']) {
    setEditing({ id: template.id, mode });
    setName(template.name);
    setTask(template.task);
    setAgent(template.agent);
    setError('');
    setNotice('');
  }

  async function save(event: FormEvent<HTMLFormElement>, template: RequestTemplate) {
    event.preventDefault();
    if (busy) return;
    setBusy(true);
    setError('');
    try {
      // The project is fixed; the change keeps the template's own task and agent unless the form changes them.
      const body = editing?.mode === 'rename'
        ? { project: template.project, name: name.trim(), task: template.task, agent: template.agent }
        : { project: template.project, name: name.trim(), task: task.trim(), agent };
      await call(csrf, `/${encodeURIComponent(template.id)}`, 'PUT', body);
      announceTemplatesChanged();
      setEditing(null);
      setNotice(`Saved “${body.name}”.`);
    } catch (failure) {
      setError(failure instanceof RequestFailure && failure.message ? failure.message : saveFailure);
    } finally {
      setBusy(false);
    }
  }

  async function remove(template: RequestTemplate) {
    if (!(await confirmLayer({ title: `Delete “${template.name}”?`, body: 'Requests already queued from it are not changed.', action: 'Delete', danger: true }))) return;
    setBusy(true);
    setError('');
    try {
      await call(csrf, `/${encodeURIComponent(template.id)}`, 'DELETE');
      announceTemplatesChanged();
      setNotice(`Deleted “${template.name}”.`);
    } catch (failure) {
      setError(failure instanceof RequestFailure && failure.message ? failure.message : saveFailure);
    } finally {
      setBusy(false);
    }
  }

  useAnnounce(notice);
  useAnnounce(error, 'assertive');
  useAnnounce(failed && !templates && loadFailure);
  const count = templates?.length ?? 0;
  if (!count) return failed ? <p className="request-templates-panel muted" data-message="note">{loadFailure} <button type="button" className="secondary" disabled={pending} onClick={retry}>Try again</button></p> : null;
  return <details className="panel request-templates-panel">
    {/* Like the Done and Stopped rows, the closed group shows how many it holds, so it never reads as an empty heading. */}
    <summary><span className="templates-summary-title">Saved requests</span>{!failed && <span className="lane-count">{count}</span>}<Icon name="next"/></summary>
    {!failed && <p className="muted" data-message="note">{count} saved</p>}
    <p className="muted">Saved requests are wording you use again, such as “Update the opening hours on the contact page”. Start a new request from one in its project. Only the person who saved it, or an admin, can rename, edit or delete it.</p>
    {notice && <p className="muted" data-message="note">{notice}</p>}
    {error && <p className="error" data-message="error">{error}</p>}
    {projects.map((project) => {
      const rows = (templates ?? []).filter((template) => template.project === project);
      if (rows.length === 0) return null;
      return <section key={project} className="template-group" aria-labelledby={`templates-${project}`}>
        <h3 id={`templates-${project}`}><FolderName label={folderName(project)}/></h3>
        <ul className="template-list">
          {rows.map((template) => <li key={template.id} className="template-row" data-template-id={template.id}>
            <div className="template-heading"><strong className="template-name">{template.name}</strong><span className="muted">Assign to: {agentLabel(agents, template.agent)}</span></div>
            {editing?.id === template.id ? <form className="template-form" aria-label={editing.mode === 'rename' ? `Rename ${template.name}` : `Edit ${template.name}`} onSubmit={(event) => void save(event, template)}>
              <label htmlFor={`template-name-${template.id}`}>Name</label>
              <input id={`template-name-${template.id}`} maxLength={80} required autoComplete="off" value={name} onChange={(event) => setName(event.target.value)}/>
              {editing.mode === 'edit' && <>
                <AgentField id={`template-agent-${template.id}`} agents={agents} value={agent} onChange={setAgent}/>
                <label htmlFor={`template-task-${template.id}`}>Request</label>
                <textarea id={`template-task-${template.id}`} rows={4} maxLength={262144} required value={task} onChange={(event) => setTask(event.target.value)}/>
              </>}
              <div className="actions">
                <button type="submit" disabled={busy || !name.trim() || (editing.mode === 'edit' && !task.trim())} aria-describedby={!busy && (!name.trim() || (editing.mode === 'edit' && !task.trim())) ? `template-save-reason-${template.id}` : undefined}>{busy ? 'Saving…' : 'Save changes'}</button>
                {!busy && (!name.trim() || (editing.mode === 'edit' && !task.trim())) && <p className="muted disabled-reason" id={`template-save-reason-${template.id}`}>{!name.trim() ? 'Enter a name to save it.' : 'Enter a request to save it.'}</p>}
                <button type="button" className="secondary" disabled={busy} onClick={() => setEditing(null)}>Cancel</button>
              </div>
            </form> : <>
              <p className="template-task">{template.task}</p>
              {template.can_edit ? <div className="actions">
                <button type="button" className="secondary" disabled={busy} onClick={() => startEditing(template, 'rename')}>Rename</button>
                <IconButton icon="edit" label="Edit" disabled={busy} onClick={() => startEditing(template, 'edit')} />
                <IconButton icon="trash" label="Delete" disabled={busy} onClick={() => void remove(template)} />
              </div> : <p className="muted">Saved by someone else. Ask them or an admin to change it.</p>}
            </>}
          </li>)}
        </ul>
      </section>;
    })}
  </details>;
}

// A saved request supplies all of the request. A project's page names only the folder to choose, and all the folders of that project.
type RequestStart = RequestTemplate | { project: string; folders: string[] };
let nextStart: RequestStart | null = null;
export function startNextRequestFrom(template: RequestStart) {
  nextStart = template;
}
export function takeNextStart() {
  const start = nextStart;
  nextStart = null;
  return start;
}

const failureWords = (failure: unknown) => failure instanceof RequestFailure && failure.message ? failure.message : saveFailure;

// SavedRequests lists saved requests as rows on Tasks and schedules. A row opens in place for the whole request; Use
// opens New request filled in, and Repeat opens New schedule filled in.
export function SavedRequests({ csrf, agents, onUse, onRepeat }: { csrf: string; agents?: AgentChoice[]; onUse: (template: RequestTemplate) => void; onRepeat: (template: RequestTemplate) => void }) {
  const { templates, failed, pending, retry } = useRequestTemplates();
  const [editing, setEditing] = useState<RequestTemplate | null>(null);

  async function remove(template: RequestTemplate) {
    if (!(await confirmLayer({ title: `Delete “${template.name}”?`, body: 'Requests already queued from it are not changed.', action: 'Delete', danger: true }))) return;
    const signedIn = sameSession();
    try {
      await call(csrf, `/${encodeURIComponent(template.id)}`, 'DELETE');
      if (!signedIn()) return;
      announceTemplatesChanged();
      notify(`Deleted “${template.name}”.`);
      document.getElementById('saved-title')?.focus();
    } catch (failure) {
      if (signedIn()) notify(failureWords(failure), 'error');
    }
  }

  // A server that does not offer saved requests gets no empty heading.
  if (!templates && !failed && !pending) return null;
  return <section className="panel saved-requests" aria-labelledby="saved-title">
    <h2 id="saved-title" tabIndex={-1}>Saved requests</h2>
    {!templates && !failed && pending && <LoadingRows/>}
    {!templates && failed && <ListError message={loadFailure} retry={retry} pending={pending}/>}
    {templates?.length === 0 && <p className="muted">Save a finished request to reuse it.</p>}
    {templates?.map((template) => <SavedRequest key={template.id} template={template} agents={agents} onUse={onUse} onRepeat={onRepeat} onEdit={setEditing} onDelete={(row) => void remove(row)}/>)}
    {editing && <EditSavedRequest key={editing.id} csrf={csrf} agents={agents} template={editing} onClose={() => setEditing(null)}/>}
  </section>;
}

function SavedRequest({ template, agents, onUse, onRepeat, onEdit, onDelete }: { template: RequestTemplate; agents?: AgentChoice[] } & Record<'onUse' | 'onRepeat' | 'onEdit' | 'onDelete', (template: RequestTemplate) => void>) {
  const folderLabel = useFolderLabel();
  const [open, setOpen] = useState(false);
  const more = `saved-more-${template.id}`;
  return <article className="schedule-row" data-template-id={template.id}>
    <div className="schedule-line">
      <span className="schedule-mark" aria-hidden="true"><Icon name="bookmark"/></span>
      <div className="schedule-name">
        <h3><button type="button" className="schedule-open" aria-expanded={open} aria-controls={open ? more : undefined} data-whole onClick={() => setOpen(!open)}><span>{template.name}</span><Icon name="next"/></button></h3>
      </div>
      <div className="schedule-glance">
        <span className="schedule-project"><FolderName label={folderLabel(template.project)}/></span>
        {template.agent && <Face name={agentLabel(agents, template.agent)} agent/>}
      </div>
      <button type="button" className="secondary" aria-label={`Use ${template.name}`} onClick={() => onUse(template)}>Use</button>
      <MenuButton label={`More for ${shorten(template.name)}`} className="page-more" menuClassName="page-more-menu">
        <button type="button" onClick={() => onRepeat(template)}>Repeat on a schedule</button>
        {template.can_edit && <>
          <button type="button" onClick={() => onEdit(template)}>Edit</button>
          <button type="button" className="danger-text" onClick={() => onDelete(template)}>Delete</button>
        </>}
      </MenuButton>
    </div>
    {open && <div className="schedule-more" id={more}><p className="schedule-task">{template.task}</p></div>}
  </article>;
}

function EditSavedRequest({ csrf, agents, template, onClose }: { csrf: string; agents?: AgentChoice[]; template: RequestTemplate; onClose: () => void }) {
  const [agent, setAgent] = useState(template.agent);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  useAnnounce(error, 'assertive');

  async function save(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (busy) return;
    const data = new FormData(event.currentTarget);
    const body = { project: template.project, name: String(data.get('name')).trim(), task: String(data.get('task')).trim(), agent };
    if (!body.name || !body.task) {
      setError(body.name ? 'Enter a request to save it.' : 'Enter a name to save it.');
      return;
    }
    const signedIn = sameSession();
    setBusy(true);
    setError('');
    try {
      await call(csrf, `/${encodeURIComponent(template.id)}`, 'PUT', body);
      if (!signedIn()) return;
      announceTemplatesChanged();
      onClose();
      notify(`Saved “${body.name}”.`);
    } catch (failure) {
      setError(failureWords(failure));
      setBusy(false);
    }
  }

  return <Sheet open onClose={onClose} className="request-composer schedule-sheet" labelledBy="edit-saved-title">
    <h2 id="edit-saved-title">Edit saved request</h2>
    <form autoComplete="off" onSubmit={(event) => void save(event)}>
      <label htmlFor="saved-name">Name</label>
      <input id="saved-name" name="name" maxLength={80} required defaultValue={template.name}/>
      <label htmlFor="saved-task">Request</label>
      <textarea id="saved-task" name="task" rows={4} maxLength={262144} required defaultValue={template.task}/>
      <AgentField id="saved-agent" agents={agents} value={agent} onChange={setAgent}/>
      {error && <p className="error" data-message="error">{error}</p>}
      <div className="composer-actions">
        <button type="button" className="secondary" disabled={busy} onClick={onClose}>Cancel</button>
        <button type="submit" disabled={busy}>{busy ? 'Saving…' : 'Save changes'}</button>
      </div>
    </form>
  </Sheet>;
}

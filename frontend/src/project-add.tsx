import { useRef, useState, type FormEvent } from 'react';
import { endToast, notify } from './actions';
import { useAnnounce } from './announcer';
import { IconButton } from './icons';
import { MenuButton, Sheet } from './layer';
import { messageOf, notebookCall, NotebookError, type PageInfo } from './notebook-api';
import { notebookHref } from './notebook-links';
import { notebookTemplates } from './notebooks';
import { FolderChoices, follow, keepFocus, makeMain, moveFolders, useOpen, type Editing } from './project-edit';
import { ProjectPictureMark } from './project-pictures';
import { Select } from './select';

// changed reads the folders of the session again, so a new notebook is known at once.
type Adding = Editing & { changed: () => void };

// noteNotebook is the notebook a project's new note goes in: the main folder, else the one with the newest page. Only a
// project with several notebooks and no main one needs the page lists, and it has no answer until they are all read.
export function noteNotebook(main: string, books: string[], list?: (alias: string) => { pages?: PageInfo[] } | undefined) {
  if (books.includes(main)) return main;
  if (books.length <= 1) return books[0];
  if (!list) return undefined;
  let newest = books[0];
  let time = -Infinity;
  for (const alias of books) {
    const loaded = list(alias);
    if (!loaded) return undefined;
    for (const page of loaded.pages ?? []) {
      const updated = Date.parse(page.updated_at);
      if (updated > time) { newest = alias; time = updated; }
    }
  }
  return newest;
}

// useNewNote opens the form for a new note and moves the focus into it and back. writing is the destination the form was
// opened with, and stays while the form is open.
export function useNewNote(destination?: string) {
  const [writing, setWriting] = useState<string>();
  const newNote = destination ? () => {
    setWriting(writing ?? destination);
    // The menu gives focus back to its button as it closes.
    window.setTimeout(() => document.querySelector<HTMLInputElement>('.new-page > input')?.focus());
  } : undefined;
  function cancel() {
    setWriting(undefined);
    document.querySelector<HTMLButtonElement>('.project-add button, .project-new')?.focus();
  }
  return { writing, setWriting, newNote, cancel };
}

// ProjectAdd is the + of a project's page and of Assets: everything that can be started or put in there. With nothing
// but a request to start, it is a plain button.
export function ProjectAdd({ label = 'Add to project', newRequest, newNote, newNotebook, adding }: { newNotebook?: () => void; label?: string; newRequest?: () => void; newNote?: () => void; adding?: Adding }) {
  const [open, setOpen] = useState<'folders' | 'notebook'>();
  const box = useRef<HTMLSpanElement>(null);
  const close = () => setOpen(undefined);
  if (!adding && !newNote && !newNotebook) return newRequest && <IconButton icon="plus" className="project-new" label="New request" onClick={newRequest}/>;
  return <span ref={box} className="project-add">
    <MenuButton label={label} icon="plus" className="page-more" menuClassName="page-more-menu">
      {newRequest && <button type="button" onClick={newRequest}>New request</button>}
      {newNote && <button type="button" onClick={newNote}>New note</button>}
      {(adding || newNotebook) && <button type="button" onClick={newNotebook ?? (() => setOpen('notebook'))}>New notebook</button>}
      {adding && <button type="button" onClick={() => setOpen('folders')}>Add folders</button>}
    </MenuButton>
    {adding && open === 'folders' && <FolderChoices {...adding} button={() => box.current?.querySelector('button') ?? null} onClose={close}/>}
    {adding && open === 'notebook' && <NewNotebook {...adding} onClose={close}/>}
  </span>;
}

// NewNotebookButton stands where the pages of a project would be.
export function NewNotebookButton(adding: Adding) {
  const [open, setOpen] = useState(false);
  return <>
    <button type="button" className="project-start" aria-haspopup="dialog" onClick={() => setOpen(true)}>New notebook</button>
    {open && <NewNotebook {...adding} onClose={() => setOpen(false)}/>}
  </>;
}

// NewNotebook makes a notebook with or without a project and opens it. In an empty project the form itself says who will see the
// project, so the notebook becomes the main folder only as ticked there. One that is made but could not be put in stays,
// and is said to, with a second try.
export function NewNotebook({ project: fixed, initial, directory, csrf, changed, onClose }: Omit<Adding, 'project'> & { project?: Editing['project']; initial?: string; onClose: () => void }) {
  const [selected, setSelected] = useState(initial ?? '');
  const choices = !fixed && directory.editable ? directory.stored : [];
  const project = fixed ?? choices.find(item => item.id === selected);
  const [text, setText] = useState('');
  const [template, setTemplate] = useState('blank');
  const [error, setError] = useState('');
  const [shown, setShown] = useState(true);
  const [busy, setBusy] = useState(false);
  const empty = project && !project.main && !project.folders.length;
  const sending = useRef(false);
  const open = useOpen();
  const field = useRef<HTMLInputElement>(null);
  useAnnounce(error, 'assertive');
  async function create(title: string, signedIn: () => boolean) {
    // The project can have been filled meanwhile, and closing the form before anything was sent takes it back.
    const into = project && ((await directory.refresh())?.find(item => item.id === project.id) ?? project);
    const first = into && empty && shown && !into.main && !into.folders.length;
    if (!open.current || !signedIn()) return;
    endToast();
    let made: { name: string; placed: boolean };
    try {
      made = await notebookCall('', 'POST', csrf, { title, template, project: project?.id });
    } catch (failure) {
      const why = failure instanceof NotebookError && failure.code === 'not_found' ? 'This project is not available.' : messageOf(failure);
      if (!signedIn()) return;
      if (open.current) setError(why);
      else notify(`${title} was not made. ${why}`, 'error');
      if (project) void directory.refresh();
      return;
    }
    if (!signedIn()) return;
    if (!into) {
      changed();
      if (open.current) {
        onClose();
        window.location.hash = notebookHref(made.name);
      } else notify(`${title} is made`);
      return;
    }
    let problem = made.placed ? '' : `${title} is made, but it is not in ${into.name}.`;
    if (made.placed && first) {
      try { await makeMain({ directory, csrf }, into, { alias: made.name, title }, 'Someone changed this project first.'); } catch (failure) {
        problem = `${title} is not the main folder. ${messageOf(failure)}`;
      }
    }
    await directory.refresh();
    if (!signedIn()) return;
    changed();
    const stayed = open.current;
    if (stayed) onClose();
    // One that is not in the project leaves the person here, where the folders are put in.
    const href = stayed && made.placed ? notebookHref(made.name) : undefined;
    if (href) window.location.hash = href;
    if (problem) notify(problem, 'error', href, made.placed ? undefined : { text: `Add to ${into.name}`, run: () => {
      if (signedIn()) void moveFolders({ directory, csrf }, [{ alias: made.name, title, notebook: true, there: true }], into, names => `Added ${names}`, undefined, empty ? first : undefined);
    } });
    else if (!stayed) notify(`${title} is made`);
    if (href) keepFocus(() => { const heading = document.getElementById('notebook-title'); return heading?.textContent ? heading : null; });
    // The second try is what comes next, and with the focus on it the message stays.
    else if (stayed) window.setTimeout(() => {
      (document.activeElement as HTMLElement | null)?.blur();
      keepFocus(() => document.querySelector<HTMLElement>('[data-toast] button'));
    });
  }
  async function submit(event: FormEvent) {
    event.preventDefault();
    if (sending.current) return;
    setError('');
    if (!text.trim()) {
      setError('Give the notebook a title.');
      field.current?.focus();
      return;
    }
    sending.current = true;
    setBusy(true);
    await create(text.trim(), follow(directory).signedIn);
    sending.current = false;
    setBusy(false);
  }
  return <Sheet open onClose={onClose} className="request-composer project-form" labelledBy="new-notebook-title" initialFocus={() => field.current}>
    <h2 id="new-notebook-title">New notebook</h2>
    <form noValidate autoComplete="off" onSubmit={event => void submit(event)}>
      <div className="project-form-name">
        <ProjectPictureMark mark={{ notebook: true }}/>
        <input ref={field} type="text" aria-label="Title" placeholder="Title" value={text} maxLength={80} required aria-invalid={!!error && !text.trim()} aria-describedby={error ? 'new-notebook-error' : undefined}
          onChange={event => { setText(event.target.value); setError(''); }}/>
      </div>
      <label htmlFor="new-notebook-template">Start from</label>
      <Select listboxLabel="Start from" id="new-notebook-template" value={template} onChange={event => setTemplate(event.target.value)}>
        {notebookTemplates.map(option => <option key={option.id} value={option.id}>{option.label}</option>)}
      </Select>
      {choices.length > 0 && <>
        <label htmlFor="new-notebook-project">Project</label>
        <Select id="new-notebook-project" listboxLabel="Project" searchable value={project?.id ?? ''} disabled={busy} onChange={event => setSelected(event.target.value)}>
          <option value="">No project</option>
          {choices.map(item => <option key={item.id} value={item.id}>{item.name}</option>)}
        </Select>
      </>}
      {empty && <label className="project-shown"><input type="checkbox" checked={shown} onChange={event => setShown(event.target.checked)}/> <span>Show {project.name} to everyone who can open this notebook</span></label>}
      {error && <p id="new-notebook-error" data-message="error">{error}</p>}
      <div className="confirm-layer-actions">
        <button type="button" className="secondary" onClick={onClose}>Cancel</button>
        <button type="submit" aria-disabled={busy}>Create notebook</button>
      </div>
    </form>
  </Sheet>;
}

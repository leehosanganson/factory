import { useEffect, useId, useRef, useState, type FormEvent, type ReactNode } from 'react';
import { PartlySaved, endToast, notify, runAction } from './actions';
import { useAnnounce } from './announcer';
import { CardPopover } from './card-popover';
import { Icon, Tooltip } from './icons';
import { confirmLayer, MenuButton, Sheet } from './layer';
import { notebookHref } from './notebook-links';
import { notebookCall } from './notebook-api';
import { byTitle, type Folder, type useProjects } from './project-directory';
import type { ApiError } from './api';
import { changeProject, createProject, deleteProject, moveFolder, projectHref, type StoredProject } from './project-groups';
import { PictureGlyph, PictureChoice, ProjectPictureMark, type Mark } from './project-pictures';
import './project-edit.css';

type Directory = ReturnType<typeof useProjects>;
type Edit = { directory: Directory; csrf: string };
const nameLimit = 80;
const why = (error: unknown) => (error as Error).message;
const listed = (names: string[]) => names.length > 1 ? `${names.slice(0, -1).join(', ')} and ${names.at(-1)}` : names[0];

// keepFocus waits for the control that has the focus to leave the page, then moves the focus to what find returns. It
// stops when the person moves on to another control.
export function keepFocus(find: () => HTMLElement | null | undefined, frames = 30, held?: Element) {
  requestAnimationFrame(() => {
    const active = document.activeElement;
    if (active && active !== document.body) {
      if (frames > 0 && (!held || held === active)) keepFocus(find, frames - 1, active);
      return;
    }
    const target = find();
    if (target) target.focus({ preventScroll: true });
    else if (frames > 0) keepFocus(find, frames - 1, held);
  });
}

// follow remembers the session and the page an action began on. Its answer can be late: it moves the page and the focus
// only while here is true, and says and sends nothing more once signedIn is false.
export function follow({ signedIn }: Directory) {
  const { hash } = window.location;
  return { signedIn, here: () => signedIn() && window.location.hash === hash };
}

// useOpen says whether a form is still open when its answer comes.
export function useOpen() {
  const open = useRef(false);
  useEffect(() => {
    open.current = true;
    return () => { open.current = false; };
  }, []);
  return open;
}

const heading = () => document.getElementById('project-title');
const onScreen = (element: Element) => { const { top, bottom } = element.getBoundingClientRect(); return top >= 0 && bottom <= innerHeight; };

// showResult brings the result and its Undo into view, for a change made on a card further down, then gives the focus
// to next when that is still on the screen, or to the title.
function showResult(next?: () => HTMLElement | undefined) {
  requestAnimationFrame(() => {
    document.querySelector('[data-toast]')?.scrollIntoView({ block: 'nearest' });
    keepFocus(() => { const target = next?.(); return target && onScreen(target) ? target : heading(); });
  });
}

// MainMark stands on the folder whose readers are the project's readers.
export function MainMark() {
  return <span className="project-main" role="img" aria-label="Main folder" title="Main folder"><Icon name="pin"/></span>;
}

const askMain = (folder: string) => confirmLayer({
  title: `Make ${folder} the main folder?`, body: `Everyone who can open ${folder} will see this project’s name.`, action: 'Make main',
});

// makeMain chooses the main folder. A folder that left the project meanwhile is told apart from a project that is gone.
export async function makeMain({ directory, csrf }: Edit, project: StoredProject, { alias, title }: Pick<Folder, 'alias' | 'title'>, changed?: string) {
  try { return await changeProject(project.id, { name: project.name, revision: project.revision, main: alias }, csrf, changed); } catch (error) {
    if ((error as { cause?: ApiError }).cause?.status !== 404) throw error;
    const now = (await directory.refresh())?.find(item => item.id === project.id);
    throw now && !now.folders.includes(alias) ? new Error(`${title} is not in ${now.name} any more.`, { cause: error }) : error;
  }
}

// moveFolders puts folders into a project, or takes them out with to null. What each folder leaves is what this person saw.
// The first folder of an empty project becomes its main one right after it is in, and only when the question said so. next
// is the control that gets the focus. main, when given, is the answer the person already gave.
export async function moveFolders({ directory, csrf }: Edit, folders: Folder[], to: StoredProject | null, label: (names: string) => string, next?: () => HTMLElement | undefined, main?: boolean) {
  const { signedIn, here } = follow(directory);
  const moves = folders.map(folder => ({ ...folder, leftAt: undefined as number | null | undefined, home: directory.stored.find(project => project.folders.includes(folder.alias)) }));
  // Whether the project is empty, and the name and revision the question is about, are what the server has now.
  const into = to && ((await directory.refresh())?.find(project => project.id === to.id) ?? to);
  const first = into && !into.main && !into.folders.length && main !== false ? folders[0] : undefined;
  if (!signedIn() || first && !main && !await askMain(first.title) || !signedIn()) return;
  const moved: typeof moves = [];
  const left: string[] = [];
  const said: string[] = [];
  // steps are what an undo still has to do, so a second one after a failure goes on where the first stopped.
  let steps: { title: string; run: () => Promise<unknown>; main?: { project: string; alias: string } }[] | undefined;
  const back: string[] = [];
  const lost: string[] = [];
  // empty are the old projects that lost their main folder by this move and by nothing else.
  let empty: StoredProject[] = [];
  endToast();
  await runAction({ wanted: signedIn, partly: () => said.length > 0, label: () => {
    const done = label(listed(moved.map(move => move.title)));
    return said.length ? [`${done}${left.length ? `, but not ${listed(left)}` : ''}.`, ...said].join(' ') : done;
  }, run: async () => {
    let done = '';
    let unmade = false;
    let reason = '';
    for (const move of moves) {
      if (!signedIn()) return;
      try { move.leftAt = (await moveFolder(move.alias, to?.id ?? null, move.home?.id ?? null, csrf)).left_revision; } catch (error) {
        left.push(move.title);
        reason = why(error);
        continue;
      }
      moved.push(move);
      if (!into || move.alias !== first?.alias || !signedIn()) continue;
      done = `${move.title} is the main folder.`;
      try { await makeMain({ directory, csrf }, into, move, 'Someone changed this project first.'); } catch (error) {
        done = `${move.title} is not the main folder. ${why(error)}`;
        unmade = true;
      }
    }
    if (!signedIn()) return;
    if (!moved.length) throw new Error(`${listed(left)} could not be moved. ${reason}`);
    // Only the server knows that this move took out the main folder. What this page shows can be old.
    const after = moved.some(move => move.leftAt) ? await directory.refresh() : undefined;
    empty = moved.flatMap(({ home, leftAt }) => after?.filter(item => leftAt && item.id === home?.id && item.revision === leftAt) ?? []);
    if (reason || unmade) said.push(...[reason, done].filter(Boolean));
  }, undo: async () => {
    const { signedIn, here } = follow(directory);
    // The last one goes back first, so a main folder leaves when it is the only one left.
    steps ??= moved.slice().reverse().flatMap(({ alias, title, home }) => [
      { title, run: () => moveFolder(alias, home?.id ?? null, to?.id ?? null, csrf) },
      // The revision is the one right after the move, so any later change refuses this and stays.
      ...(home?.main === alias ? [{ title, main: { project: home.id, alias }, run: async () => {
        const old = empty.find(item => item.id === home.id);
        if (old) await changeProject(old.id, { name: old.name, revision: old.revision, main: alias }, csrf);
      } }] : []),
    ]);
    try {
      for (let step = steps[0]; step; step = steps[0]) {
        const { title, main } = step;
        let failed: unknown;
        try { await step.run(); } catch (error) { failed = error; }
        if (!signedIn()) return;
        if (main) {
          // An answer that got lost can have made it the main folder.
          const now = (await directory.refresh())?.find(project => project.id === main.project);
          if (now?.main !== main.alias) {
            const status = ((failed as Error | undefined)?.cause as ApiError | undefined)?.status;
            if (failed && (!status || status >= 500)) throw new PartlySaved(`${title} is back, but it is not the main folder. ${why(failed)}`);
            lost.push(title);
          }
        } else if (failed) throw back.length ? new PartlySaved(`Only ${listed(back)} went back. ${why(failed)}`) : failed;
        else back.push(title);
        steps.shift();
      }
    } finally {
      await directory.refresh();
      if (here()) keepFocus(heading);
    }
    if (lost.length) throw new PartlySaved(lost.length > 1 ? `${listed(lost)} are back, but they are not the main folders.` : `${lost[0]} is back, but it is not the main folder.`, true);
  } });
  await directory.refresh();
  if (here()) showResult(next);
}

type Choice = { id: string; name: string; mark: Mark; note?: string; on?: boolean; main?: boolean };

// Choices is one searchable list of folders or projects. Arrow keys move and Enter picks while the search has the focus.
function Choices({ label, choices, multiple, autoFocus, onPick }: { label: string; choices: Choice[]; multiple?: boolean; autoFocus?: boolean; onPick: (id: string) => void }) {
  const id = useId();
  const [text, setText] = useState('');
  const [active, setActive] = useState(0);
  const words = text.trim().toLowerCase();
  const shown = choices.filter(choice => `${choice.name}\n${choice.note ?? ''}\n${choice.id}`.toLowerCase().includes(words));
  const index = Math.min(active, shown.length - 1);
  return <div className="label-picker project-choices">
    <div className="command-search"><Icon name="search"/><input type="text" role="combobox" aria-label={label} placeholder={label} autoComplete="off" value={text} data-autofocus={autoFocus || undefined}
      aria-expanded="true" aria-controls={`${id}-list`} aria-activedescendant={shown.length ? `${id}-${index}` : undefined}
      onChange={event => { setText(event.target.value); setActive(0); }}
      onKeyDown={event => {
        if (event.nativeEvent.isComposing || !['ArrowDown', 'ArrowUp', 'Enter'].includes(event.key)) return;
        event.preventDefault();
        if (!shown.length) return;
        if (event.key === 'Enter') onPick(shown[index].id);
        else setActive((index + (event.key === 'ArrowDown' ? 1 : shown.length - 1)) % shown.length);
      }}/></div>
    {shown.length ? <div role="listbox" aria-multiselectable={multiple} aria-label={label} id={`${id}-list`} className="assignee-menu">
      {shown.map((choice, at) => <div key={choice.id} id={`${id}-${at}`} role="option" aria-selected={!!choice.on} className="assignee-option" data-active={at === index}
        ref={element => { if (at === index && active) element?.scrollIntoView({ block: 'nearest' }); }}
        onPointerDown={event => { if (event.pointerType === 'mouse') event.preventDefault(); }} onClick={() => onPick(choice.id)}>
        <ProjectPictureMark mark={choice.mark}/><span className="project-choice-name"><span className="assignee-option-name">{choice.name}</span>{choice.main && <MainMark/>}</span>
        {choice.note && <span className="muted">{choice.note}</span>}{choice.on && <Icon name="check"/>}
      </div>)}
    </div> : <p className="muted">{words ? 'No matches' : 'No other folders'}</p>}
  </div>;
}

const folderChoice = (folder: Folder, chosen: string[], home?: StoredProject): Choice =>
  ({ id: folder.alias, name: folder.title, mark: { id: folder.alias, notebook: folder.notebook }, note: home?.name, on: chosen.includes(folder.alias) });
const toggle = (chosen: string[], alias: string) => chosen.includes(alias) ? chosen.filter(item => item !== alias) : [...chosen, alias];

// PictureButton shows the picture of a project and opens the choice of all of them.
function PictureButton({ id, picture, name, onPick }: { id?: string; picture: string; name: string; onPick: (picture: string) => void }) {
  const [open, setOpen] = useState(false);
  const button = useRef<HTMLButtonElement>(null);
  return <>
    <button ref={button} type="button" className="picture-button" aria-label="Change picture" aria-haspopup="dialog" aria-expanded={open} onClick={() => setOpen(!open)}>
      {id ? <ProjectPictureMark size={20} mark={{ id, picture, name }}/> : <span className="project-tile project-picture no-picture"><PictureGlyph picture={picture}/></span>}<Tooltip label="Change picture"/>
    </button>
    {open && <CardPopover label="Picture" anchor={() => button.current} returnFocus={() => button.current} onClose={() => setOpen(false)}>
      <PictureChoice value={picture} id={id} onPick={value => { setOpen(false); if (value !== picture) onPick(value); }}/>
    </CardPopover>}
  </>;
}

// makePlace gives a new project its own notebook, so that notes and requests can start in it at once. Without a helper that can
// make one the project stays empty, and its page offers the ways to add a folder.
async function makePlace({ directory, csrf }: Edit, project: StoredProject, changed: () => void) {
  const { signedIn } = follow(directory);
  try {
    const made = await notebookCall<{ name: string; placed: boolean }>('', 'POST', csrf, { title: project.name, template: 'blank', project: project.id });
    if (!signedIn()) return;
    changed();
    if (made.placed) await makeMain({ directory, csrf }, project, { alias: made.name, title: project.name });
  } catch { /* The page of the project shows what it holds. */ }
  if (signedIn()) await directory.refresh();
}

// A person does not wait longer than this for the place. It still arrives on the page of the project.
const placeWait = 3000;

// NewProject is the one small form that makes a project. The first folder chosen becomes the main one; without a folder it
// gets its own notebook.
export function NewProject({ directory, csrf, changed, onClose }: Edit & { changed: () => void; onClose: () => void }) {
  const [name, setName] = useState('');
  const [picture, setPicture] = useState('');
  const [chosen, setChosen] = useState<string[]>([]);
  const [error, setError] = useState('');
  const [busy, setBusy] = useState(false);
  const sending = useRef(false);
  const open = useOpen();
  const field = useRef<HTMLInputElement>(null);
  useAnnounce(error, 'assertive');
  const housed = directory.stored.flatMap(project => project.folders);
  const free = directory.aliases.filter(alias => !housed.includes(alias)).map(directory.folderOf).sort(byTitle);
  // A folder that left the list since it was ticked is not sent. When it was the main one, no other takes its place: the
  // person chooses again.
  const folders = free.some(folder => folder.alias === chosen[0]) ? chosen.flatMap(alias => free.find(folder => folder.alias === alias) ?? []) : [];
  async function create(event: FormEvent) {
    event.preventDefault();
    if (sending.current) return;
    setError('');
    if (!name.trim()) {
      setError('Give the project a name.');
      field.current?.focus();
      return;
    }
    if (chosen.length && !folders.length) {
      setChosen([]);
      setError('Choose the folders again.');
      return;
    }
    const { signedIn } = follow(directory);
    sending.current = true;
    setBusy(true);
    endToast();
    let project: StoredProject;
    try {
      project = await createProject({ name: name.trim(), picture }, folders[0], csrf);
    } catch (failure) {
      if (open.current) setError(why(failure));
      else if (signedIn()) notify(`${name.trim()} was not made. ${why(failure)}`, 'error');
      sending.current = false;
      setBusy(false);
      void directory.refresh();
      return;
    }
    const left: string[] = [];
    let reason = '';
    for (const { alias, title } of folders.slice(1)) {
      if (!signedIn()) return;
      try { await moveFolder(alias, project.id, null, csrf); } catch (failure) {
        if (!signedIn()) return;
        left.push(title);
        reason = why(failure);
      }
    }
    if (folders.length) await directory.refresh();
    else await Promise.race([makePlace({ directory, csrf }, project, changed), new Promise(done => window.setTimeout(done, placeWait))]);
    if (!signedIn()) return;
    const href = projectHref(project.id);
    const stayed = open.current;
    if (stayed) {
      onClose();
      window.location.hash = href;
    }
    if (left.length) notify(`${project.name} is made, but ${listed(left)} could not be put in. ${reason}`, 'error', stayed ? href : undefined);
    else if (!stayed) notify(`${project.name} is made`);
    if (stayed) window.setTimeout(() => {
      (document.activeElement as HTMLElement | null)?.blur();
      keepFocus(() => heading()?.textContent === project.name ? heading() : null);
    });
  }
  return <Sheet open onClose={onClose} className="request-composer project-form" labelledBy="new-project-title" initialFocus={() => field.current}>
    <h2 id="new-project-title">New project</h2>
    <form noValidate autoComplete="off" onSubmit={event => void create(event)}>
      <div className="project-form-name">
        <PictureButton picture={picture} name={name} onPick={setPicture}/>
        <input ref={field} type="text" aria-label="Name" placeholder="Name" value={name} maxLength={nameLimit} required aria-invalid={!!error && !name.trim()} aria-describedby={error ? 'new-project-error' : undefined}
          onChange={event => { setName(event.target.value); setError(''); }}/>
      </div>
      {free.length > 0 && <details className="project-import">
        <summary>Include{folders.length ? ' · ' + folders.length : ''}</summary>
        <Choices label="Add folders" multiple onPick={alias => { setError(''); setChosen(toggle(folders.map(folder => folder.alias), alias)); }}
        choices={free.map(folder => ({ ...folderChoice(folder, folders.map(item => item.alias)), main: folders[0]?.alias === folder.alias }))}/>
      </details>}
      {error && <p id="new-project-error" data-message="error">{error}</p>}
      <div className="confirm-layer-actions">
        <button type="button" className="secondary" onClick={onClose}>Cancel</button>
        <button type="submit" aria-disabled={busy}>Create project</button>
      </div>
    </form>
  </Sheet>;
}

export type Editing = Edit & { project: StoredProject };

// FolderChoices lists every folder that is not in this project. One in another project says which.
export function FolderChoices({ project, directory, csrf, button, onClose }: Editing & { button: () => HTMLElement | null; onClose: () => void }) {
  const [chosen, setChosen] = useState<string[]>([]);
  const home = (alias: string) => directory.stored.find(item => item.folders.includes(alias));
  const others = directory.aliases.filter(alias => !project.folders.includes(alias)).map(directory.folderOf)
    .sort((a, b) => Number(!!home(a.alias)) - Number(!!home(b.alias)) || byTitle(a, b));
  const folders = chosen.flatMap(alias => others.find(folder => folder.alias === alias) ?? []);
  return <CardPopover label="Add folders" anchor={button} returnFocus={button} onClose={onClose}>
    <Choices label="Find a folder" multiple autoFocus onPick={alias => setChosen(old => toggle(old, alias))} choices={others.map(folder => folderChoice(folder, chosen, home(folder.alias)))}/>
    {others.length > 0 && <div className="project-choices-foot"><button type="button" disabled={!folders.length} onClick={() => {
      onClose();
      void moveFolders({ directory, csrf }, folders, project, names => `Added ${names}`);
    }}>Add</button></div>}
  </CardPopover>;
}

// AddFolders is the way to start in a project that is empty.
export function AddFolders(edit: Editing) {
  const [open, setOpen] = useState(false);
  const button = useRef<HTMLButtonElement>(null);
  return <>
    <button ref={button} type="button" className="project-first" aria-haspopup="dialog" aria-expanded={open} onClick={() => setOpen(!open)}>Add folders</button>
    {open && <FolderChoices {...edit} button={() => button.current} onClose={() => setOpen(false)}/>}
  </>;
}

// FolderMenu is the menu on a folder's card. The main folder has one only for who may choose another.
export function FolderMenu({ folder, project, directory, csrf, children }: Editing & { folder: Folder; children?: ReactNode }) {
  const [moving, setMoving] = useState(false);
  const box = useRef<HTMLSpanElement>(null);
  const button = () => box.current?.querySelector('button') ?? null;
  const main = project.main === folder.alias;
  const others = directory.stored.filter(item => item.id !== project.id);
  const allowed = !main || project.can_manage;
  if (!allowed && !children) return null;
  async function move(to: StoredProject | null) {
    const at = project.folders.indexOf(folder.alias);
    await moveFolders({ directory, csrf }, [folder], to, name => to ? `Moved ${name} to ${to.name}` : `Took out ${name}`, () => {
      const menus = document.querySelectorAll<HTMLElement>('.folder-caption .folder-menu button');
      return menus[Math.min(at, menus.length - 1)] ?? document.querySelector<HTMLElement>('.page-actions .page-more button') ?? undefined;
    });
  }
  async function choose() {
    if (!await askMain(folder.title)) return;
    const { signedIn, here } = follow(directory);
    const before = project.main;
    endToast();
    await runAction({ label: `${folder.title} is the main folder`, wanted: signedIn, run: () => makeMain({ directory, csrf }, project, folder),
      // It sends what this change returned. After any later one the server refuses it: that one stays.
      undo: before ? async ({ id, name, revision }) => {
        const { here } = follow(directory);
        await changeProject(id, { name, revision, main: before }, csrf, 'The project has changed since.').finally(directory.refresh);
        if (here()) keepFocus(heading);
      } : undefined });
    await directory.refresh();
    if (here()) showResult();
  }
  return <span ref={box} className={children ? 'project-options' : 'folder-menu'}>
    <MenuButton label={children ? 'Project options' : `Options for ${folder.title}`} className="page-more" menuClassName="page-more-menu">
      {children}
      {children && <a href={notebookHref(folder.alias)}>{folder.title}</a>}
      {allowed && others.length > 0 && <button type="button" onClick={() => setMoving(true)}>Move to…</button>}
      {allowed && <button type="button" onClick={() => void move(null)}>Take out</button>}
      {project.can_manage && !main && <button type="button" onClick={() => void choose()}>Make main</button>}
    </MenuButton>
    {moving && <CardPopover label={`Move ${folder.title} to`} anchor={() => box.current} returnFocus={button} onClose={() => setMoving(false)}>
      <Choices label="Find a project" autoFocus choices={others.map(item => ({ id: item.id, name: item.name, mark: { id: item.id, picture: item.picture, name: item.name } }))}
        onPick={id => { setMoving(false); void move(others.find(item => item.id === id)!); }}/>
    </CardPopover>}
  </span>;
}

// ProjectMenu holds what is done to a whole project.
export function ProjectMenu({ project, directory, csrf, rename, book, children }: Editing & { rename: () => void; book?: Folder; children?: ReactNode }) {
  async function remove() {
    if (!await confirmLayer({ title: `Delete ${project.name}?`, body: 'Its folders stay.', action: 'Delete project', danger: true })) return;
    const { signedIn, here } = follow(directory);
    let left = false;
    endToast();
    await runAction({ label: `Deleted ${project.name}`, wanted: signedIn, run: async () => {
      try { await deleteProject(project.id, csrf); } catch (error) { throw new Error(`${project.name} was not deleted. ${why(error)}`, { cause: error }); }
      if (!here()) return;
      window.location.hash = '#everything';
      left = true;
    } });
    await directory.refresh();
    if (left) keepFocus(() => document.getElementById('everything-title'));
  }
  const actions = <>
    {children}
    <button type="button" onClick={rename}>Rename</button>
    {project.can_manage && <button type="button" className="danger-text" onClick={() => void remove()}>Delete project</button>}
  </>;
  if (book) return <FolderMenu folder={book} {...{ project, directory, csrf }}>{actions}</FolderMenu>;
  return <MenuButton label="Project options" className="page-more" menuClassName="page-more-menu">{actions}</MenuButton>;
}

// ProjectPicture changes the picture in place.
export function ProjectPicture({ project, directory, csrf }: Editing) {
  return <PictureButton id={project.id} picture={project.picture} name={project.name} onPick={picture => {
    endToast();
    void runAction({ label: 'Picture changed', quiet: true, wanted: directory.signedIn, run: () => changeProject(project.id, { name: project.name, revision: project.revision, picture }, csrf) }).then(directory.refresh);
  }}/>;
}

// ProjectName is the title of a project's page. A press turns it into a field: Enter or leaving it saves, Escape does
// not. A refusal keeps the field and its words. Then only Enter tries again, from the project as it is now; leaving the
// field shows the present name.
export function ProjectName({ project, directory, csrf, editing, setEditing, setProblem }: Editing & { editing: boolean; setEditing: (editing: boolean) => void; setProblem: (problem: string) => void }) {
  if (!editing) return <button type="button" className="project-name" title="Rename" onClick={() => setEditing(true)}>{project.name}</button>;
  return <NameField {...{ project, directory, csrf, setProblem }} done={() => { setProblem(''); setEditing(false); keepFocus(() => document.querySelector<HTMLElement>('.project-name')); }}/>;
}

function NameField({ project, directory, csrf, setProblem, done }: Editing & { setProblem: (problem: string) => void; done: () => void }) {
  const [name, setName] = useState(project.name);
  const [failed, setFailed] = useState(false);
  const revision = useRef(project.revision);
  const busy = useRef(false);
  const refused = useRef(false);
  const fresh = useRef<Promise<void>>(undefined); // The read after a refusal. The next try waits for it.
  const open = useOpen();
  function refuse(problem: string) {
    setFailed(true);
    setProblem(problem);
  }
  async function save(left: boolean) {
    const next = name.trim();
    if (busy.current) return;
    if (next === project.name || (left && (!next || refused.current))) return done();
    endToast();
    if (!next) return refuse('Give the project a name.');
    busy.current = true;
    await fresh.current;
    const { signedIn } = follow(directory);
    const result = await runAction({ label: `Renamed to ${next}`, quiet: true, inlineFailure: true, wanted: signedIn,
      run: () => changeProject(project.id, { name: next, revision: revision.current }, csrf) });
    const read = directory.refresh();
    if (result.ok) {
      await read;
      if (open.current) done();
      return;
    }
    if (!open.current) {
      if (signedIn()) notify(`${project.name} was not renamed to ${next}. ${why(result.error)}`, 'error');
      return;
    }
    busy.current = false;
    refused.current = true;
    fresh.current = read.then(projects => { revision.current = projects?.find(item => item.id === project.id)?.revision ?? revision.current; });
    refuse(why(result.error));
  }
  return <input className="project-name" type="text" aria-label="Project name" value={name} maxLength={nameLimit} autoComplete="off" aria-invalid={failed} aria-describedby={failed ? 'project-problem' : undefined}
    ref={element => { if (element && !element.dataset.ready) { element.dataset.ready = 'true'; element.focus(); element.select(); } }}
    onChange={event => { setName(event.target.value); setFailed(false); setProblem(''); }}
    onBlur={() => void save(true)}
    onKeyDown={event => {
      if (event.nativeEvent.isComposing) return;
      if (event.key === 'Enter') { event.preventDefault(); void save(false); }
      if (event.key === 'Escape') { event.preventDefault(); open.current = false; busy.current = true; done(); }
    }}/>;
}

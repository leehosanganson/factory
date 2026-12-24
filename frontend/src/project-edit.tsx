import { useId, useRef, useState, type FormEvent } from 'react';
import { PartlySaved, notify, runAction } from './actions';
import { useAnnounce } from './announcer';
import { CardPopover } from './card-popover';
import { Icon, IconButton, Tooltip } from './icons';
import { confirmLayer, MenuButton, Sheet } from './layer';
import type { Folder, useProjects } from './project-directory';
import { changeProject, createProject, deleteProject, moveFolder, projectHref, type StoredProject } from './project-groups';
import { PictureChoice, ProjectMark, type Mark } from './project-pictures';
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
  return <span className="project-main" role="img" aria-label="Main folder" title="Main folder: who can open it can see the project"><Icon name="pin"/></span>;
}

const askMain = (folder: string) => confirmLayer({
  title: `Make ${folder} the main folder?`, body: `Everyone who can open ${folder} will see this project’s name.`, action: 'Make main',
});

// moveFolders puts folders into a project, or takes them out with to null. The first folder of an empty project becomes
// its main one in the same step, after the question.
async function moveFolders({ directory, csrf }: Edit, folders: Folder[], to: StoredProject | null, label: string) {
  const first = to && !to.main && !to.folders.length ? folders[0] : undefined;
  if (first && !await askMain(first.title)) return;
  const moves = folders.map(folder => {
    const home = directory.stored.find(project => project.folders.includes(folder.alias));
    return { ...folder, from: home?.id ?? null, main: home?.main === folder.alias };
  });
  await runAction({ label, run: async () => {
    const moved: string[] = [];
    for (const { alias, title, from } of moves) {
      try { await moveFolder(alias, to?.id ?? null, from, csrf); } catch (error) {
        throw new Error((moved.length ? `Only ${listed(moved)} moved. ` : '') + why(error), { cause: error });
      }
      moved.push(title);
    }
    if (!to || !first) return;
    try { await changeProject(to.id, { name: to.name, revision: to.revision, main: first.alias }, csrf); } catch (error) {
      throw new Error(`${first.title} is in the project, but it is not the main folder. ${why(error)}`, { cause: error });
    }
  }, undo: async () => {
    // The last one goes back first, so a main folder leaves when it is the only one left.
    const back: string[] = [];
    try {
      for (const { alias, title, from, main } of moves.slice().reverse()) {
        await moveFolder(alias, from, to?.id ?? null, csrf);
        back.push(title);
        const home = main && (await directory.refresh())?.find(project => project.id === from);
        if (main && !home) throw new Error('It is not the main folder.');
        if (home) await changeProject(home.id, { name: home.name, revision: home.revision, main: alias }, csrf);
      }
    } catch (error) {
      if (!back.length) throw error;
      throw new PartlySaved(`Only ${listed(back)} went back. ${why(error)}`);
    } finally {
      await directory.refresh();
      keepFocus(heading);
    }
  } });
  await directory.refresh();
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
        <ProjectMark mark={choice.mark}/><span className="assignee-option-name">{choice.name}</span>
        {choice.note && <span className="muted">{choice.note}</span>}{choice.main && <MainMark/>}{choice.on && <Icon name="check"/>}
      </div>)}
    </div> : <p className="muted">{words ? 'No matches' : 'No other folders'}</p>}
  </div>;
}

const folderChoice = (folder: Folder, chosen: string[], home?: StoredProject): Choice =>
  ({ id: folder.alias, name: folder.title, mark: { notebook: folder.notebook }, note: home?.name, on: chosen.includes(folder.alias) });
const byTitle = (a: Folder, b: Folder) => a.title.localeCompare(b.title, undefined, { numeric: true });
const toggle = (chosen: string[], alias: string) => chosen.includes(alias) ? chosen.filter(item => item !== alias) : [...chosen, alias];

// PictureButton shows the picture of a project and opens the choice of all of them.
export function PictureButton({ picture, name, onPick }: { picture: string; name: string; onPick: (picture: string) => void }) {
  const [open, setOpen] = useState(false);
  const button = useRef<HTMLButtonElement>(null);
  return <>
    <button ref={button} type="button" className="picture-button" aria-label="Change picture" aria-haspopup="dialog" aria-expanded={open} onClick={() => setOpen(!open)}>
      {picture || name.trim() ? <ProjectMark mark={{ picture, name }}/> : <span className="project-tile project-picture no-picture"><Icon name="plus"/></span>}<Tooltip label="Change picture"/>
    </button>
    {open && <CardPopover label="Picture" anchor={() => button.current} returnFocus={() => button.current} onClose={() => setOpen(false)}>
      <PictureChoice value={picture} name={name} onPick={value => { setOpen(false); if (value !== picture) onPick(value); }}/>
    </CardPopover>}
  </>;
}

// NewProject is the one small form that makes a project. The first folder chosen becomes the main one.
export function NewProject({ directory, csrf, onClose }: Edit & { onClose: () => void }) {
  const [name, setName] = useState('');
  const [picture, setPicture] = useState('');
  const [chosen, setChosen] = useState<string[]>([]);
  const [error, setError] = useState('');
  const [busy, setBusy] = useState(false);
  const field = useRef<HTMLInputElement>(null);
  useAnnounce(error, 'assertive');
  const housed = directory.stored.flatMap(project => project.folders);
  const free = directory.aliases.filter(alias => !housed.includes(alias)).map(directory.folderOf).sort(byTitle);
  // A folder that left the list since it was ticked is not sent.
  const folders = chosen.filter(alias => free.some(folder => folder.alias === alias));
  async function create(event: FormEvent) {
    event.preventDefault();
    if (busy) return;
    setError('');
    if (!name.trim()) {
      setError('Give the project a name.');
      field.current?.focus();
      return;
    }
    setBusy(true);
    let project: StoredProject;
    try {
      project = await createProject({ name: name.trim(), picture, folder: folders[0] }, csrf);
    } catch (failure) {
      setError(why(failure));
      setBusy(false);
      void directory.refresh();
      return;
    }
    const left: string[] = [];
    let reason = '';
    for (const alias of folders.slice(1)) {
      try { await moveFolder(alias, project.id, null, csrf); } catch (failure) {
        left.push(directory.folderOf(alias).title);
        reason = why(failure);
      }
    }
    await directory.refresh();
    onClose();
    const href = projectHref(project.id);
    window.location.hash = href;
    if (left.length) notify(`The project is made, but ${listed(left)} could not be put in. ${reason}`, 'error', href);
    window.setTimeout(() => {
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
      {free.length > 0 && <Choices label="Add folders" multiple onPick={alias => setChosen(old => toggle(old, alias))}
        choices={free.map(folder => ({ ...folderChoice(folder, folders), main: folders[0] === folder.alias }))}/>}
      {error && <p id="new-project-error" data-message="error">{error}</p>}
      <div className="confirm-layer-actions">
        <button type="button" className="secondary" onClick={onClose}>Cancel</button>
        <button type="submit" aria-disabled={busy}>Create project</button>
      </div>
    </form>
  </Sheet>;
}

type Editing = Edit & { project: StoredProject };

// AddFolders lists every folder that is not in this project. One in another project says which.
export function AddFolders({ project, directory, csrf, words }: Editing & { words?: boolean }) {
  const [open, setOpen] = useState(false);
  const [chosen, setChosen] = useState<string[]>([]);
  const button = useRef<HTMLButtonElement>(null);
  const home = (alias: string) => directory.stored.find(item => item.folders.includes(alias));
  const others = directory.aliases.filter(alias => !project.folders.includes(alias)).map(directory.folderOf)
    .sort((a, b) => Number(!!home(a.alias)) - Number(!!home(b.alias)) || byTitle(a, b));
  const folders = chosen.flatMap(alias => others.find(folder => folder.alias === alias) ?? []);
  const show = () => { setChosen([]); setOpen(!open); };
  const popup = { ref: button, 'aria-haspopup': 'dialog', 'aria-expanded': open, onClick: show } as const;
  return <>
    {words ? <button type="button" className="secondary" {...popup}>Add folders</button>
      : <IconButton icon="plus" label="Add folders" className="project-new" {...popup}/>}
    {open && <CardPopover label="Add folders" anchor={() => button.current} returnFocus={() => button.current} onClose={() => setOpen(false)}>
      <Choices label="Find a folder" multiple autoFocus onPick={alias => setChosen(old => toggle(old, alias))} choices={others.map(folder => folderChoice(folder, chosen, home(folder.alias)))}/>
      {others.length > 0 && <div className="project-choices-foot"><button type="button" disabled={!folders.length} onClick={() => {
        setOpen(false);
        void moveFolders({ directory, csrf }, folders, project, `Added ${listed(folders.map(folder => folder.title))}`).then(() => showResult());
      }}>Add</button></div>}
    </CardPopover>}
  </>;
}

// FolderMenu is the menu on a folder's card. The main folder has one only for who may choose another.
export function FolderMenu({ folder, project, directory, csrf }: Editing & { folder: Folder }) {
  const [moving, setMoving] = useState(false);
  const box = useRef<HTMLSpanElement>(null);
  const button = () => box.current?.querySelector('button') ?? null;
  const main = project.main === folder.alias;
  const others = directory.stored.filter(item => item.id !== project.id);
  if (main && !project.can_manage) return null;
  async function move(to: StoredProject | null) {
    const at = project.folders.indexOf(folder.alias);
    await moveFolders({ directory, csrf }, [folder], to, to ? `Moved ${folder.title} to ${to.name}` : `Took out ${folder.title}`);
    showResult(() => {
      const menus = document.querySelectorAll<HTMLElement>('.folder-menu button');
      return menus[Math.min(at, menus.length - 1)];
    });
  }
  async function makeMain() {
    if (!await askMain(folder.title)) return;
    const before = project.main;
    await runAction({ label: `${folder.title} is the main folder`, run: () => changeProject(project.id, { name: project.name, revision: project.revision, main: folder.alias }, csrf),
      undo: before ? async () => {
        const now = (await directory.refresh())?.find(item => item.id === project.id) ?? project;
        await changeProject(now.id, { name: now.name, revision: now.revision, main: before }, csrf).finally(directory.refresh);
        keepFocus(heading);
      } : undefined });
    await directory.refresh();
    showResult();
  }
  return <span ref={box} className="folder-menu">
    <MenuButton label={`Options for ${folder.title}`} className="page-more" menuClassName="page-more-menu">
      {others.length > 0 && <button type="button" onClick={() => setMoving(true)}>Move to…</button>}
      <button type="button" onClick={() => void move(null)}>Take out</button>
      {project.can_manage && !main && <button type="button" onClick={() => void makeMain()}>Make main</button>}
    </MenuButton>
    {moving && <CardPopover label={`Move ${folder.title} to`} anchor={button} returnFocus={button} onClose={() => setMoving(false)}>
      <Choices label="Find a project" autoFocus choices={others.map(item => ({ id: item.id, name: item.name, mark: { picture: item.picture, name: item.name } }))}
        onPick={id => { setMoving(false); void move(others.find(item => item.id === id)!); }}/>
    </CardPopover>}
  </span>;
}

// ProjectMenu holds what is done to a whole project.
export function ProjectMenu({ project, directory, csrf, rename }: Editing & { rename: () => void }) {
  async function remove() {
    if (!await confirmLayer({ title: `Delete ${project.name}?`, body: 'Its folders stay.', action: 'Delete project', danger: true })) return;
    const result = await runAction({ label: `Deleted ${project.name}`, run: async () => {
      await deleteProject(project.id, csrf);
      window.location.hash = '#everything';
    } });
    await directory.refresh();
    if (result.ok) keepFocus(() => document.getElementById('everything-title'));
  }
  return <MenuButton label="Project options" className="page-more" menuClassName="page-more-menu">
    <button type="button" onClick={rename}>Rename</button>
    {project.can_manage && <button type="button" className="danger-text" onClick={() => void remove()}>Delete project</button>}
  </MenuButton>;
}

// ProjectPicture changes the picture in place.
export function ProjectPicture({ project, directory, csrf }: Editing) {
  return <PictureButton picture={project.picture} name={project.name} onPick={picture => {
    void runAction({ label: 'Picture changed', quiet: true, run: () => changeProject(project.id, { name: project.name, revision: project.revision, picture }, csrf) }).then(directory.refresh);
  }}/>;
}

// ProjectName is the title of a project's page. A press turns it into a field: Enter or leaving it saves, Escape does
// not. A refusal keeps the field and its words; the next try starts from the project as it is now.
export function ProjectName({ project, directory, csrf, editing, setEditing, setProblem }: Editing & { editing: boolean; setEditing: (editing: boolean) => void; setProblem: (problem: string) => void }) {
  const button = useRef<HTMLButtonElement>(null);
  if (!editing) return <button ref={button} type="button" className="project-name" title="Rename" onClick={() => setEditing(true)}>{project.name}</button>;
  return <NameField {...{ project, directory, csrf, setProblem }} done={() => { setProblem(''); setEditing(false); keepFocus(() => document.querySelector<HTMLElement>('.project-name')); }}/>;
}

function NameField({ project, directory, csrf, setProblem, done }: Editing & { setProblem: (problem: string) => void; done: () => void }) {
  const [name, setName] = useState(project.name);
  const [failed, setFailed] = useState(false);
  const revision = useRef(project.revision);
  const busy = useRef(false);
  async function save(left: boolean) {
    if (busy.current) return;
    if (name.trim() === project.name || (left && !name.trim())) return done();
    busy.current = true;
    const result = name.trim() ? await runAction({ label: `Renamed to ${name.trim()}`, quiet: true, inlineFailure: true,
      run: () => changeProject(project.id, { name: name.trim(), revision: revision.current }, csrf) }) : { ok: false as const, error: new Error('Give the project a name.') };
    const now = (await directory.refresh())?.find(item => item.id === project.id);
    busy.current = false;
    if (result.ok) return done();
    revision.current = now?.revision ?? revision.current;
    setFailed(true);
    setProblem(why(result.error));
  }
  return <input className="project-name" type="text" aria-label="Project name" value={name} maxLength={nameLimit} autoComplete="off" aria-invalid={failed} aria-describedby={failed ? 'project-problem' : undefined}
    ref={element => { if (element && !element.dataset.ready) { element.dataset.ready = 'true'; element.focus(); element.select(); } }}
    onChange={event => { setName(event.target.value); setFailed(false); setProblem(''); }}
    onBlur={() => void save(true)}
    onKeyDown={event => {
      if (event.nativeEvent.isComposing) return;
      if (event.key === 'Enter') { event.preventDefault(); void save(false); }
      if (event.key === 'Escape') { event.preventDefault(); busy.current = true; done(); }
    }}/>;
}

import { useContext, useEffect, useLayoutEffect, useRef, useState, type KeyboardEvent, type ReactNode } from 'react';
import { useAnnounce } from './announcer';
import { api } from './api';
import { phoneLayout } from './layout';
import { addDays, localDay } from './calendar-days';
import { useClockWords } from './card-clock';
import { AgentNames, Face } from './face';
import { hueStyle } from './project-look';
import type { GoalListItem } from './goals';
import { Icon, IconButton, IconLink, Tooltip } from './icons';
import { NewPage } from './notebooks';
import { PageTypeMark } from './page-type-mark';
import type { PageInfo } from './notebook-api';
import { pageTypes, typeOf } from './page-types';
import { notebookHref, pageHref } from './notebook-links';
import { Picture } from './picture';
import { ListError, LoadingRows, Page } from './page';
import { useNarrowScreen } from './phone-fold';
import { byTitle, startFolder, type Folder, type useProjects } from './project-directory';
import type { StoredProject } from './project-groups';
import { NewNotebookButton, noteNotebook, ProjectAdd, useNewNote } from './project-add';
import { AddFolders, FolderMenu, MainMark, ProjectMenu, ProjectName, ProjectPicture } from './project-edit';
import { MenuButton } from './layer';
import { ProjectLock } from './project-lock';
import { ProjectPeopleButton, useProjectAccess } from './project-people';
import { ProjectPictureMark } from './project-pictures';
import { observePage, unavailable, useProjectPages, usePreview, type PreviewCache } from './project-preview';
import { ProjectCanvas, useProjectView } from './project-canvas';
import { Excerpt, RequestRow } from './project-parts';
import { GitHubIssues } from './github-issues';
import { useRecentFolders } from './repository-field';
import { useRequests } from './resource-loads';
import { requestStatus } from './status';
import { threadLabel, type Thread } from './thread-card';
import { dueDayWords, dueWords } from './due-dates';
import { Updated, UpdatedLine } from './updated';
import './project-page.css';

type Directory = ReturnType<typeof useProjects>;

// A failed retry keeps its button. On success, move to the restored link only if the reader stayed put.
function useRetryFocus(error: string, pending: boolean | undefined, retry: () => void, selector: string) {
  const button = useRef<Element | null>(null);
  useAnnounce(!pending && error, 'assertive');
  useLayoutEffect(() => {
    if (pending || !button.current) return;
    if (!error && !button.current.isConnected && document.activeElement === document.body) {
      (document.querySelector<HTMLElement>(selector) ?? document.getElementById('project-title'))?.focus();
    }
    button.current = null;
  }, [error, pending, selector]);
  return () => {
    if (pending) return;
    button.current = document.activeElement;
    retry();
  };
}

function People({ main, csrf, changed, menu }: { menu?: boolean; main: string; csrf: string; changed: () => void }) {
  const { access, read } = useProjectAccess(csrf, main);
  const project = access?.projects.find(item => item.project === main);
  return access && project ? <ProjectPeopleButton project={project} menu={menu} access={access} csrf={csrf} read={read} changed={changed}/> : <ProjectLock name={main}/>;
}

function GoalRow({ goal }: { goal: GoalListItem }) {
  const { done, total } = goal.progress;
  const due = dueWords(goal.due_date ?? undefined, false, new Date(), true);
  const progress = total ? `${done} of ${total} done` : 'No tickets yet';
  const details = [progress, due?.text].filter(Boolean).join(' · ');
  return <a className="project-goal" href={`#goal/${encodeURIComponent(goal.id)}`} aria-label={`${goal.name}, ${details}`}>
    <span className="two-lines">{goal.name}</span>
    {!!total && <progress value={done} max={total} aria-label={progress}/>}
    <span className="goal-detail">{progress}
      {goal.due_date && <time dateTime={goal.due_date} className={due?.overdue ? 'overdue' : ''}>{dueDayWords(goal.due_date, false, false)}</time>}
    </span><Tooltip label={details}/>
  </a>;
}

// ProjectGoals asks for one folder's goals by name, and for all of them when the project holds several.
function ProjectGoals({ folders, version }: { folders: string[]; version: number }) {
  const key = JSON.stringify(folders);
  const [goals, setGoals] = useState<GoalListItem[]>();
  const [error, setError] = useState('');
  const [pending, setPending] = useState(false);
  const [attempt, setAttempt] = useState(0);
  useEffect(() => {
    const controller = new AbortController();
    const { signal } = controller;
    const own: string[] = JSON.parse(key);
    if (!own.length) return setGoals([]);
    api<{ goals: GoalListItem[] }>('/v1/goals' + (own.length > 1 ? '' : `?project=${encodeURIComponent(own[0])}`), { signal })
      .then(value => {
        if (signal.aborted) return;
        setGoals(value.goals.filter(goal => !goal.closed && own.includes(goal.project)));
        setError('');
      }).catch(() => { if (!signal.aborted) setError('Goals could not be loaded.'); })
      .finally(() => { if (!signal.aborted) setPending(false); });
    return () => controller.abort();
  }, [attempt, key, version]);
  const retry = useRetryFocus(goals ? '' : error, pending, () => { setPending(true); setAttempt(value => value + 1); }, '.project-goals a');
  if (!goals && error) return <ListError message={error} pending={pending} retry={retry}/>;
  if (!goals?.length) return null;
  return <section aria-label="Open goals" className="project-goals">
    <h2>Goals</h2>
    {goals.map(goal => <GoalRow key={goal.id} goal={goal}/>)}
  </section>;
}

function Upcoming({ rows }: { rows: Thread[] }) {
  const today = useClockWords(() => localDay(new Date()));
  const next = rows.flatMap(thread => {
    const start = thread.start_date && thread.start_date >= today && thread.start_date !== thread.due_date;
    const day = start ? thread.start_date : thread.due_date;
    return day && day >= today ? [{ thread, day, start }] : [];
  }).sort((a, b) => a.day.localeCompare(b.day)).slice(0, 3);
  if (!next.length) return null;
  return <section className="project-next" aria-label="Upcoming tickets">
    <h2>Up next</h2>
    {next.map(({ thread, day, start }) => <div key={thread.id} className="project-row">
      <time dateTime={day}>{day === today ? 'Today' : day === addDays(today, 1) ? 'Tomorrow' : dueDayWords(day, false, false)}</time>
      <a href={'#request/' + encodeURIComponent(thread.id)}><span className="sr-only">{start ? 'Starts' : 'Due'} </span><span className="two-lines">{threadLabel(thread)}</span></a>
    </div>)}
  </section>;
}

function Finished({ rows }: { rows: Thread[] }) {
  const done = rows.filter(row => requestStatus(row).key === 'done').sort((a, b) =>
    Date.parse(b.completed_at || b.updated_at) - Date.parse(a.completed_at || a.updated_at)).slice(0, 5);
  if (!done.length) return null;
  return <section className="project-finished" aria-label="Finished tickets">
    <h2>Finished tickets</h2>
    {done.map(thread => <RequestRow key={thread.id} thread={thread} finished/>)}
  </section>;
}

type Item = { folder: string; page: PageInfo };
const titleOf = ({ page }: Item) => page.title || page.file;

// linksOf gives each page the pages it links to, and after them those that link to it.
function linksOf(pages: Item[]) {
  const byHref = new Map(pages.map(item => [pageHref(item.folder, item.page.file), item]));
  const wires = pages.flatMap(from => (from.page.links ?? []).flatMap(file => {
    const to = byHref.get(pageHref(from.folder, file));
    return to && to !== from ? [[from, to]] : [];
  }));
  const near = new Map(pages.map(item => [item.page, new Set<Item>()]));
  for (const [from, to] of wires) near.get(from.page)!.add(to);
  for (const [from, to] of wires) near.get(to.page)!.add(from);
  return near;
}

function PageCard({ folder, page, linked, cache }: Item & { linked: Item[]; cache: PreviewCache }) {
  const { target, failed, text, retry, pending } = usePreview(folder, page, cache, undefined, observePage);
  const title = page.title || page.file;
  const href = pageHref(folder, page.file);
  const again = useRetryFocus(failed ? `Could not preview ${title}. Try again.` : '', pending, retry, `.project-caption a[href="${CSS.escape(href)}"]`);
  const refresh = <IconButton icon="refresh" label={`Retry preview of ${title}`} aria-disabled={pending} onClick={again}/>;
  return <div ref={target} className="project-card">
    <div className="project-caption">
      <PageTypeMark type={page.type}/><a href={href}><span className="two-lines">{title}</span></a><Updated time={page.updated_at}/>
      {failed && text !== undefined && refresh}
    </div>
    <div className="project-paper">
      {failed && text === undefined ? <div className="project-retry" data-message="error"><Icon name="page"/>{refresh}</div>
        : text !== undefined && <Excerpt text={text} title={title}/>}
    </div>
    {!!linked.length && <div className="project-links" role="group" aria-label={'Linked to ' + title}>
      <Icon name="link"/>
      {linked.slice(0, 2).map(item => <a key={pageHref(item.folder, item.page.file)} href={pageHref(item.folder, item.page.file)}><span>{titleOf(item)}</span></a>)}
      {linked.length > 2 && <span title={linked.slice(2).map(titleOf).join(', ')}>+{linked.length - 2}</span>}
    </div>}
  </div>;
}

const picturesAtFirst = 12;

function moveInGrid(event: KeyboardEvent<HTMLDivElement>) {
  if (event.altKey || event.ctrlKey || event.metaKey || event.shiftKey) return;
  const grid = event.currentTarget;
  const items = Array.from(grid.querySelectorAll<HTMLElement>('.project-caption a, .page-picture'));
  const at = items.indexOf(event.target as HTMLElement);
  const width = getComputedStyle(grid).gridTemplateColumns.split(' ').length;
  const step = { ArrowLeft: -1, ArrowRight: 1, ArrowUp: -width, ArrowDown: width }[event.key];
  if (at < 0 || !step) return;
  event.preventDefault();
  items[at + step]?.focus();
}

function Pictures({ pictures }: { pictures: { folder: string; file: string; updated_at?: string }[] }) {
  const [all, setAll] = useState(false);
  if (!pictures.length) return null;
  return <section aria-label="Pictures">
    <div className="project-section-head"><h2>Pictures</h2>
      {!all && pictures.length > picturesAtFirst && <button type="button" className="quiet" onClick={() => setAll(true)}>Show all</button>}
    </div>
    <div className="project-pictures" onKeyDown={moveInGrid}>
      {(all ? pictures : pictures.slice(0, picturesAtFirst)).map(({ folder, file, updated_at }) => <div key={folder + '/' + file}><Picture address={file} alt={file} notebook={folder} updated={updated_at}/><Updated time={updated_at}/></div>)}
    </div>
  </section>;
}

function BookError({ title, error, pending, retry }: { title: string; error?: string; pending?: boolean; retry: () => void }) {
  const again = useRetryFocus(error ? title + ': ' + error : '', pending, retry, '.project-card a, .project-open, .folder-caption a');
  return error && <div className="project-book-error">
    <Icon name="book"/><span>{title}</span><span>{error}</span>
    <IconButton icon="refresh" label={'Retry ' + title} aria-disabled={pending} onClick={again}/>
  </div>;
}

function Assets({ books, lists, directory, search, newNote }: {
  books: Folder[]; lists: ReturnType<typeof useProjectPages>; directory: Directory; search: string; newNote?: () => void;
}) {
  const { pages, loading } = lists;
  const linked = linksOf(pages);
  const standalone = !directory.current?.stored;
  const empty = books.length > 0 && !loading && !pages.length && books.every(book => lists.books.get(book.alias)?.pages);
  useAnnounce(loading && 'Loading pages', 'polite', 1000);
  return <>
    {books.map(({ alias, title }) => {
      const list = lists.books.get(alias);
      return <BookError key={alias} title={title} error={directory.missing ? unavailable : directory.failed && list?.error === unavailable ? undefined : list?.error}
        pending={directory.missing ? directory.checking : list?.pending} retry={directory.missing ? directory.retryAccess : () => void lists.retry(alias)}/>;
    })}
    <div className="project-types">{pageTypes.map(type => {
      const items = pages.filter(({ page }) => typeOf(page.type) === type);
      if (!items.length) return null;
      return <section key={type.value} aria-label={type.many} data-single={items.length === 1}>
        <div className="project-section-head">
          <h2>{type.many}</h2>
          {items.length > 6 && <span className="project-count">{items.length}</span>}
          {items.length > 6 && <a href={search + '&kind=' + type.value} aria-label={'View all ' + type.many.toLowerCase()}>View all</a>}
        </div>
        <div className="project-pages" onKeyDown={moveInGrid}>
          {items.slice(0, 6).map(({ folder, page }) => <PageCard key={pageHref(folder, page.file)} folder={folder} page={page} linked={[...linked.get(page)!]} cache={directory.cache}/>)}
        </div>
      </section>;
    })}</div>
    {loading && <LoadingRows/>}
    {empty && <div className="project-paper project-empty"><span>No pages yet.</span>
      {newNote && <div className="project-starts"><button type="button" className="page-create project-start" onClick={newNote}>New note</button></div>}</div>}
    {standalone && books.length > 0 && lists.books.get(books[0].alias)?.pages && <a className="project-open" href={notebookHref(books[0].alias)}>Open notes</a>}
  </>;
}

// FolderCaption names a folder inside a project somebody made. Its link opens the notebook, or everything of a code folder.
function FolderCaption({ folder, project, directory, csrf, hidden }: { hidden: boolean; folder: Folder; project: StoredProject; directory: Directory; csrf: string }) {
  const { alias, title, notebook, there } = folder;
  const main = project.main === alias;
  return <div className="project-caption folder-caption" hidden={hidden}>
    <Icon name={notebook ? 'book' : 'code'}/>
    {there ? <a href={notebook ? notebookHref(alias) : '#everything?' + new URLSearchParams({ project: alias })}>{title}</a> : <span className="folder-away">{title} · Not available</span>}
    {main ? <MainMark/> : <ProjectLock name={alias}/>}
    {!notebook && <UpdatedLine time={folder.updated} by={folder.updatedBy}/>}
    {directory.editable && <FolderMenu {...{ folder, project, directory, csrf }}/>}
  </div>;
}

function ProjectFolders({ project, directory, csrf, changed, pages }: { pages: Item[]; project: StoredProject; directory: Directory; csrf: string; changed: () => void }) {
  const [expanded, setExpanded] = useState(false);
  const folders = project.folders.map(directory.folderOf).sort((a, b) =>
    Number(b.alias === project.main) - Number(a.alias === project.main) || byTitle(a, b));
  if (!folders.length) return <div className="project-paper project-empty">{directory.editable && <div className="project-starts">
    <AddFolders {...{ project, directory, csrf }}/><NewNotebookButton {...{ project, directory, csrf, changed }}/>
  </div>}</div>;
  // A project of code only has no pages yet.
  const first = directory.editable && !directory.failed && folders.every(folder => folder.there && !folder.notebook) && <NewNotebookButton {...{ project, directory, csrf, changed }}/>;
  const shown = new Set(pageTypes.flatMap(type => pages.filter(item => typeOf(item.page.type) === type).slice(0, 6).map(item => item.folder)));
  return <section aria-label="Assets">
    <div className="project-section-head">
      <h2>Assets</h2>{first}
      {!!shown.size && <button type="button" className="quiet" aria-expanded={expanded} onClick={() => setExpanded(!expanded)}>Links to notes</button>}
    </div>
    <div className="project-sources">
      {folders.map(folder => <FolderCaption key={folder.alias} hidden={!expanded && shown.has(folder.alias)} {...{ folder, project, directory, csrf }}/>)}
    </div>
  </section>;
}

const projectsFailure = 'Projects could not be loaded.';

// useReadAgain is the error of a list of projects that could not be read, on a page without one and above one read before.
function useReadAgain(directory: Directory) {
  const [pending, setPending] = useState(false);
  const failed = directory.unread || directory.stale;
  const retry = useRetryFocus(failed ? projectsFailure : '', pending, () => {
    setPending(true);
    void directory.refresh().finally(() => setPending(false));
  }, '#project-title');
  return failed && <ListError message={projectsFailure} pending={pending} retry={retry}/>;
}

type Props = { showBacklog: () => void; directory: Directory; role: string; csrf: string; changed: () => void; onNewRequest: (folder: string, folders: string[]) => void };
export function ProjectPage(props: Props) {
  const { directory } = props;
  const project = directory.current;
  const heading = <span className="sr-only">Project</span>;
  const unread = useReadAgain(directory);
  useAnnounce(!project && !directory.waiting && !directory.unread && 'Not available', 'assertive');
  if (directory.waiting) return <Page id="project" title={heading}><LoadingRows/></Page>;
  if (directory.unread) return <Page id="project" title={heading}>{unread}</Page>;
  if (!project) return <Page id="project" title="Not available"><a href="#everything">Assets</a></Page>;
  return <ProjectContents {...props} project={project} unread={unread}/>;
}

function rank(thread: Thread) {
  const { key } = requestStatus(thread);
  return key === 'needs_you' ? 0 : key === 'review' ? 1 : 2;
}

const phoneRequests = 4;

function ProjectContents({ showBacklog, directory, role, csrf, changed, project, unread, onNewRequest }: Props & { project: NonNullable<Directory['current']>; unread: ReactNode }) {
  const { main, name, folders, mark, stored } = project;
  const code = !stored && directory.folderOf(main);
  const editable = !!stored && directory.editable;
  const { recent } = useRecentFolders();
  const start = startFolder(project, directory.folderOf, recent);
  const newRequest = start ? () => onNewRequest(start, folders) : undefined;
  const [renaming, setRenaming] = useState(false);
  const [problem, setProblem] = useState('');
  useAnnounce(problem, 'assertive');
  const requests = useRequests(role, directory.version, true);
  const phone = useNarrowScreen(phoneLayout);
  const [expanded, setExpanded] = useState(false);
  const list = useRef<HTMLElement>(null);
  useLayoutEffect(() => { if (expanded) list.current?.querySelectorAll('a')[phoneRequests]?.focus(); }, [expanded]);
  const rows = requests.threads.filter(thread => folders.includes(thread.project ?? ''));
  const open = rows.filter(row => requestStatus(row).key !== 'done').sort((a, b) => rank(a) - rank(b) || Date.parse(b.updated_at) - Date.parse(a.updated_at));
  const collapsed = phone && !expanded && open.length >= phoneRequests + 2;
  const error = requests.state === 'failed' ? 'Tickets could not be loaded.' : requests.state === 'partial' ? 'Some tickets could not be loaded. This list is not complete.' : '';
  const retry = useRetryFocus(error, requests.pending, requests.retry, '.project-requests a, .project-finished a');
  const retryList = useRetryFocus(directory.failed ? 'Notes unavailable. Try again.' : '', directory.pending, directory.retry, '.project-caption a, .project-open');
  useAnnounce(requests.state === 'loading' && 'Loading tickets', 'polite', 1000);
  const [view, setView] = useProjectView();
  const canvas = view === 'canvas' && folders.length > 0;
  const search = '#everything?' + new URLSearchParams(stored ? { group: stored.id } : { project: main });
  // Without the notebook list, each notebook folder of a project is still tried.
  const books = directory.loading || (directory.failed && !stored) ? [] : stored
    ? folders.map(directory.folderOf).filter(folder => folder.there && folder.notebook)
    : 'notebook' in mark && mark.notebook ? [{ alias: main, title: name, notebook: true, there: !directory.missing }] : [];
  const aliases = books.map(book => book.alias);
  const lists = useProjectPages(books.filter(book => book.there).map(book => book.alias), directory.reads);
  const target = noteNotebook(main, aliases, alias => lists.books.get(alias));
  const { writing, newNote, cancel } = useNewNote(target);
  const adding = editable && folders.length ? { project: stored, directory, csrf, changed } : undefined;
  const noTickets = stored && !open.length && requests.state === 'done' && !directory.loading && !lists.loading;
  const firstSteps = noTickets && !rows.length && !lists.pages.length && !lists.pictures.length && newNote && newRequest && !writing && books.every(book => lists.books.get(book.alias)?.pages);
  const id = stored?.id ?? main;
  const agentNames = useContext(AgentNames);
  const crew = new Map<string, ReactNode>();
  for (const thread of open) {
    if (canvas || crew.size >= 5) break;
    const agentID = thread.assigned_agent || thread.run_agent || thread.agent;
    const agent = agentID && (agentNames.get(agentID) ?? agentID);
    if (thread.owner) crew.set('person:' + thread.owner, <Face name={thread.owner_name || thread.owner}/>);
    if (agent && !crew.has('agent:' + agent)) crew.set('agent:' + agent, <Face name={agent} agent/>);
  }
  const switchView = () => setView(canvas ? 'lists' : 'canvas');
  const viewLabel = canvas ? 'Show lists' : 'Show canvas';
  const options = phone && !!folders.length && !renaming && <>
    <button type="button" onClick={switchView}>{viewLabel}</button>
    <a href={search}>Search this project</a>
    {main && role === 'operator' && <People menu main={main} csrf={csrf} changed={changed}/>}
  </>;
  const add = <ProjectAdd {...{ adding, newRequest, newNote }}/>;
  return <Page id="project" className={'project-page' + (stored ? ' project-made' : '') + (canvas ? ' has-canvas' : '')}
    title={editable ? <ProjectName {...{ project: stored, directory, csrf, setProblem }} editing={renaming} setEditing={setRenaming}/> : name}
    back={<>
      <a className="project-skip" href="#project-content" onClick={event => {
        event.preventDefault();
        const content = document.querySelector<HTMLElement>('.project-desk, .canvas-frame');
        if (content?.classList.contains('canvas-frame')) content.focus();
        else (content?.querySelector<HTMLElement>('a, button') ?? content)?.focus();
      }}>Skip to content</a>
      {editable ? <ProjectPicture {...{ project: stored, directory, csrf }}/> : <ProjectPictureMark mark={mark} size={20}/>}
    </>}
    tools={<>
      {problem && <span id="project-problem" data-message="error">{problem}</span>}
      {!phone && !canvas && !!crew.size && <span className="project-crew" role="group" aria-label="On open tickets">{[...crew].slice(0, 5).map(([key, face]) => <span key={key}>{face}</span>)}</span>}
      {!phone && !!folders.length && !renaming && <IconButton icon={canvas ? 'bulletList' : 'canvas'} label={viewLabel} onClick={switchView}/>}
      {!phone && !!folders.length && !renaming && <IconLink icon="search" label="Search this project"
        href={search}/>}
      {newRequest && <GitHubIssues projects={folders} csrf={csrf} operator={role === 'operator'} added={showBacklog}/>}
      {phone && add}
      {editable ? <ProjectMenu {...{ project: stored, directory, csrf }} rename={() => setRenaming(true)}>{options}</ProjectMenu>
        : options && <MenuButton label="Project options" className="page-more" menuClassName="page-more-menu">{options}</MenuButton>}
      {!phone && add}
    </>}
    count={phone || !main ? undefined : role === 'operator' ? <People main={main} csrf={csrf} changed={changed}/> : <ProjectLock name={main}/>}
    messages={<>{code && <UpdatedLine time={code.updated} by={code.updatedBy}/>}{unread}</>}>
    {writing && <NewPage name={writing} csrf={csrf} cancel={cancel}/>}
    {canvas ? <>
      {error && <ListError message={error} pending={requests.pending} retry={retry}/>}
      {directory.failed && <ListError message="Notes unavailable." pending={directory.pending} retry={retryList}/>}
      {directory.loading || requests.state === 'loading' ? <LoadingRows/> : <ProjectCanvas home={stored ? { project: stored.id } : { folder: main }} folders={folders.map(directory.folderOf)} requests={open} {...{ directory, csrf, lists }}>
        {newNote && !writing && <button type="button" className="page-create project-start" onClick={newNote}>New note</button>}
        {newRequest && <button type="button" className="page-create project-start" onClick={newRequest}>New ticket</button>}
      </ProjectCanvas>}
    </> : <div className="project-desk" data-first={firstSteps || undefined} id="project-content" tabIndex={-1} style={hueStyle(id)}>
      <aside aria-label="Project activity">
        {error && <ListError message={error} pending={requests.pending} retry={retry}/>}
        {requests.state === 'loading' && <LoadingRows/>}
        {!!open.length && <section className="project-requests" ref={list} aria-label="Open tickets">
          <div className="project-section-head"><h2>Tickets</h2></div>
          {(collapsed ? open.slice(0, phoneRequests) : open).map(thread => <RequestRow key={thread.id} thread={thread}/>)}
          {collapsed && <button className="quiet" onClick={() => setExpanded(true)}>Show all</button>}
        </section>}
        {firstSteps ? <p className="first-steps">No tickets or notes yet.</p> : noTickets && newRequest && <button type="button" className="page-create project-start" onClick={newRequest}>New ticket</button>}
        <ProjectGoals folders={folders} version={directory.version}/>
        <Pictures pictures={lists.pictures}/>
      </aside>
      <div className="project-folders">
        {directory.failed && <ListError message="Notes unavailable." pending={directory.pending} retry={retryList}/>}
        {directory.loading ? <LoadingRows/> : <Assets {...{ books, lists, directory, search }} newNote={writing || firstSteps ? undefined : newNote}/>}
        <Upcoming rows={open}/>
        <Finished rows={rows}/>
        {stored && !directory.loading && <ProjectFolders key={stored.id} {...{ project: stored, directory, csrf, changed }} pages={lists.pages}/>}
      </div>
    </div>}
  </Page>;
}

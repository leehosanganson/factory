import { useEffect, useLayoutEffect, useRef, useState, type ReactNode } from 'react';
import { useAnnounce } from './announcer';
import { api } from './api';
import { phoneLayout } from './app-shell';
import { Updated } from './everything';
import { Face } from './face';
import type { GoalListItem } from './goals';
import { Icon, IconButton, IconLink, Tooltip } from './icons';
import { diffLines } from './line-notes';
import { Markdown } from './markdown';
import { PageTypeMark } from './page-type-mark';
import { pageBody } from './page-types';
import { NotebookError, type PageInfo, type PageList } from './notebook-api';
import { notebookHref, pageHref } from './notebook-links';
import { ListError, LoadingRows, Page } from './page';
import { useNarrowScreen } from './phone-fold';
import { byTitle, type Folder, type useProjects } from './project-directory';
import type { StoredProject } from './project-groups';
import { NewNotebookButton, ProjectAdd } from './project-add';
import { AddFolders, FolderMenu, MainMark, ProjectMenu, ProjectName, ProjectPicture } from './project-edit';
import { ProjectLock } from './project-lock';
import { ProjectPeopleButton, useProjectAccess } from './project-people';
import { EmptyProject, ProjectMark } from './project-pictures';
import { previewLoad, usePreview, type PreviewCache } from './project-preview';
import { DiffPreview, type ChangedFile, type Job } from './request-review';
import { useRecentFolders } from './repository-field';
import { requestsFailure, useRequests } from './resource-loads';
import { requestStatus } from './status';
import { type Thread, threadLabel } from './thread-card';
import { dueDayWords, dueWords } from './thread-due-date';
import { personTurn, TurnFace } from './turn';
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

function People({ main, csrf, changed }: { main: string; csrf: string; changed: () => void }) {
  const { access, read } = useProjectAccess(csrf, main);
  const project = access?.projects.find(item => item.project === main);
  return access && project ? <ProjectPeopleButton project={project} access={access} csrf={csrf} read={read} changed={changed}/> : <ProjectLock name={main}/>;
}

function GoalRow({ goal }: { goal: GoalListItem }) {
  const { done, total } = goal.progress;
  const due = dueWords(goal.due_date ?? undefined, false, new Date(), true);
  const progress = total ? `${done} of ${total} done` : 'No requests yet';
  const details = [progress, due?.text].filter(Boolean).join(' · ');
  return <div className="project-row">
    <svg className="project-progress" width="20" height="20" viewBox="0 0 20 20" fill="none" strokeWidth="3" aria-hidden="true">
      <circle cx="10" cy="10" r="8" stroke="var(--accent)" opacity=".25"/>
      <circle cx="10" cy="10" r="8" stroke="var(--accent)" pathLength="100" strokeDasharray={`${100 * done / (total || 1)} 100`} transform="rotate(-90 10 10)"/>
    </svg>
    <a href={`#goal/${encodeURIComponent(goal.id)}`} aria-label={`${goal.name}, ${details}`}>
      <span className="two-lines">{goal.name}</span><Tooltip label={details}/>
    </a>
    {goal.due_date && <time dateTime={goal.due_date} className={due?.overdue ? 'overdue' : ''}>{dueDayWords(goal.due_date).slice(4)}</time>}
  </div>;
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

// RequestRow ends with one face: the person who must act next, else the agent or the owner.
function RequestRow({ thread, finished }: { thread: Thread; finished?: boolean }) {
  const status = requestStatus(thread);
  const agent = thread.assigned_agent || thread.run_agent || thread.agent;
  const time = finished ? thread.completed_at || thread.updated_at : thread.updated_at;
  const title = threadLabel(thread);
  const turn = thread.owner || thread.mine ? personTurn(thread) : undefined;
  return <div className="project-row">
    <span role="img" aria-label={status.word} title={status.word} className={`project-mark ${status.tone}`}><Icon name={status.key === 'needs_you' ? 'warning' : status.icon}/></span>
    <a href={`#request/${encodeURIComponent(thread.id)}`} title={title}><span className="two-lines">{title}</span></a>
    <Updated time={time}/>
    {turn ? <TurnFace turn={turn}/> : agent ? <Face name={agent} agent/> : thread.owner && <Face name={thread.owner_name || thread.owner}/>}
  </div>;
}

function RecentDiff({ id, main }: { id: string; main: string }) {
  const [file, setFile] = useState<ChangedFile>();
  useEffect(() => {
    const controller = new AbortController();
    api<{ jobs?: Job[] }>(`/v1/threads/${encodeURIComponent(id)}`, { signal: controller.signal }).then(result => {
      const job = result.jobs?.at(-1);
      if (!controller.signal.aborted && job?.status === 'succeeded' && job.specification?.repository === main) {
        setFile(job.changes?.find(change => !change.binary && change.preview));
      }
    }).catch(() => { /* The request may be visible without its run. */ });
    return () => controller.abort();
  }, [id, main]);
  if (!file?.preview) return null;
  const lines = diffLines(file.preview);
  const first = lines.findIndex(line => line.kind === 'added' || line.kind === 'deleted');
  if (first < 0) return null;
  const start = Math.max(0, first - 1);
  return <div className="project-diff"><code>{file.path}</code><DiffPreview file={file} lines={lines.slice(start, start + 7)}/></div>;
}

function Finished({ rows, main, most = 5 }: { rows: Thread[]; main: string; most?: number }) {
  const done = rows.filter(row => requestStatus(row).key === 'done').sort((a, b) =>
    Date.parse(b.completed_at || b.updated_at) - Date.parse(a.completed_at || a.updated_at)).slice(0, most);
  if (!done.length) return null;
  return <section className="project-paper project-code" aria-label="Finished requests">
    {done.map((thread, index) => <div key={thread.id}>
      <RequestRow thread={thread} finished/>
      {index === 0 && <RecentDiff id={thread.id} main={main}/>}
    </div>)}
  </section>;
}

function Excerpt({ text, title }: { text: string; title: string }) {
  const box = useRef<HTMLDivElement>(null);
  useLayoutEffect(() => {
    const node = box.current!;
    const measure = () => node.classList.toggle('cut', node.scrollHeight > node.clientHeight || text.length === 1200);
    const observer = new ResizeObserver(measure);
    observer.observe(node);
    measure();
    return () => observer.disconnect();
  }, [text]);
  return <div ref={box} className="project-excerpt" inert><Markdown source={pageBody(text)} shift={1} skipTitle={title}/></div>;
}

function PageCard({ folder, page, cache }: { folder: string; page: PageInfo; cache: PreviewCache }) {
  const { target, failed, text, retry, pending } = usePreview(folder, page, cache);
  const title = page.title || page.file;
  const href = pageHref(folder, page.file);
  const again = useRetryFocus(failed ? `Could not preview ${title}. Try again.` : '', pending, retry, `.project-caption a[href="${CSS.escape(href)}"]`);
  const refresh = <IconButton icon="refresh" label={`Retry preview of ${title}`} aria-disabled={pending} onClick={again}/>;
  return <div ref={target} className="project-card">
    <div className="project-caption">
      <PageTypeMark type={page.type}/><a href={href}>{title}</a><Updated time={page.updated_at}/>
      {failed && text !== undefined && refresh}
    </div>
    <div className="project-paper">
      {failed && text === undefined ? <div className="project-retry" data-message="error"><Icon name="page"/>{refresh}</div>
        : text === undefined ? <LoadingRows/> : <Excerpt text={text} title={title}/>}
    </div>
  </div>;
}

// useNear says whether an element is on the screen, so a card further down asks for nothing yet.
function useNear() {
  const target = useRef<HTMLDivElement>(null);
  const [near, setNear] = useState(false);
  useEffect(() => {
    const observer = new IntersectionObserver(entries => setNear(entries.at(-1)!.isIntersecting));
    observer.observe(target.current!);
    return () => observer.disconnect();
  }, []);
  return { target, near };
}

// usePages reads the newest pages of a notebook. away says that no Worker reports it now.
function usePages(folder: string, version: number, away: boolean, near = true) {
  const [pages, setPages] = useState<PageInfo[]>();
  const [error, setError] = useState('');
  const [attempt, setAttempt] = useState(0);
  const [pending, setPending] = useState(false);
  const read = useRef('');
  const key = `${attempt}/${version}`;
  useEffect(() => {
    if (away) {
      read.current = '';
      setPages(undefined);
      setError('Notebook unavailable.');
      setPending(false);
      return;
    }
    if (!near || read.current === key) return;
    const controller = new AbortController();
    const { signal } = controller;
    previewLoad<PageList>(`/${encodeURIComponent(folder)}/pages`, signal).then(value => {
      if (signal.aborted) return;
      if (!Array.isArray(value.pages)) throw new Error('Unreadable page list');
      setPages(value.pages.sort((a, b) => Date.parse(b.updated_at) - Date.parse(a.updated_at)).slice(0, 6));
      setError('');
    }).catch(reason => {
      if (signal.aborted) return;
      const code = reason instanceof NotebookError ? reason.code : '';
      setError(code === 'not_found' ? 'Not available' : 'Notebook unavailable.');
    }).finally(() => {
      if (signal.aborted) return;
      read.current = key;
      setPending(false);
    });
    return () => controller.abort();
  }, [folder, key, away, near]);
  return { pages, error, pending, retry: () => { setPending(true); setAttempt(value => value + 1); } };
}

function NotebookCards({ folder, directory }: { folder: string; directory: Directory }) {
  const { version, missing, cache } = directory;
  const list = usePages(folder, version, missing);
  const { pages, error } = list;
  const pending = missing ? directory.checking : list.pending;
  const retry = useRetryFocus(!pages ? error : '', pending, missing ? directory.retryAccess : list.retry, '.project-caption a, .project-open');
  useAnnounce(!pages && !error && 'Loading pages', 'polite', 1000);
  const link = <a className="project-open" href={notebookHref(folder)}>Open notebook</a>;
  return <div className="project-pages">
    {!pages && error ? <div className="project-paper project-empty" data-message="error"><Icon name="book"/>{error === 'Not available' && folder}<span>{error}</span>
      <IconButton icon="refresh" label="Retry notebook" aria-disabled={pending} onClick={retry}/></div>
      : !pages ? <div className="project-paper"><LoadingRows/></div>
      : pages.length === 0 ? <div className="project-paper project-empty"><EmptyProject/><span>No pages yet.</span>{link}</div>
      : pages.map(page => <PageCard key={page.file} folder={folder} page={page} cache={cache}/>)}
    {pages && pages.length > 0 && link}
  </div>;
}

// NewestPage is the inside of a notebook's card: the text of the page changed last.
function NewestPage({ folder, title, page, cache }: { folder: string; title: string; page: PageInfo; cache: PreviewCache }) {
  const { target, failed, text, retry, pending } = usePreview(folder, page, cache);
  const again = useRetryFocus(failed ? `Could not preview ${title}. Try again.` : '', pending, retry, `.project-caption a[href="${CSS.escape(notebookHref(folder))}"]`);
  const refresh = <IconButton icon="refresh" label={`Retry preview of ${title}`} aria-disabled={pending} onClick={again}/>;
  return <div ref={target} className={text === undefined && !failed ? undefined : 'project-newest'}>
    {failed && text === undefined ? <div className="project-retry" data-message="error"><Icon name="page"/>{refresh}</div>
      : text === undefined ? <LoadingRows/> : <>{failed && refresh}<Excerpt text={text} title=""/></>}
  </div>;
}

function NotebookPaper({ folder, directory }: { folder: Folder; directory: Directory }) {
  const { target, near } = useNear();
  const { pages, error, pending, retry: read } = usePages(folder.alias, directory.version, false, near);
  const retry = useRetryFocus(!pages ? error && `${folder.title}: ${error}` : '', pending, read, `.project-caption a[href="${CSS.escape(notebookHref(folder.alias))}"]`);
  return <div ref={target} className="project-paper">
    {!pages && error ? <div className="project-retry" data-message="error"><span>{error}</span><IconButton icon="refresh" label={`Retry ${folder.title}`} aria-disabled={pending} onClick={retry}/></div>
      : !pages ? <LoadingRows/>
      : pages.length === 0 ? <div className="project-retry"><Icon name="page"/><span>No pages yet.</span></div>
      : <>
        {pages[0].title !== folder.title && <div className="project-latest">
          <PageTypeMark type={pages[0].type}/><span>{pages[0].title || pages[0].file}</span>
          <Updated time={pages[0].updated_at}/>
        </div>}
        <NewestPage folder={folder.alias} title={folder.title} page={pages[0]} cache={directory.cache}/>
      </>}
  </div>;
}

// FolderCaption names a folder inside a project somebody made. Its link opens the notebook, or everything of a code folder.
function FolderCaption({ folder, project, directory, csrf }: { folder: Folder; project: StoredProject; directory: Directory; csrf: string }) {
  const { alias, title, notebook, there } = folder;
  const main = project.main === alias;
  return <div className="project-caption folder-caption">
    <ProjectMark mark={{ notebook }}/>
    {there ? <a href={notebook ? notebookHref(alias) : '#everything?' + new URLSearchParams({ project: alias })}>{title}</a> : <span className="folder-away">{title}</span>}
    {main ? <MainMark/> : <ProjectLock name={alias}/>}
    {directory.editable && <FolderMenu {...{ folder, project, directory, csrf }}/>}
  </div>;
}

// FolderCards shows a project somebody made: one folder as its own page does, several as one card each, the main one first.
function FolderCards({ project, requests, directory, csrf, changed }: { project: StoredProject; requests: ReturnType<typeof useRequests>; directory: Directory; csrf: string; changed: () => void }) {
  const folders = project.folders.map(directory.folderOf).sort((a, b) =>
    Number(b.alias === project.main) - Number(a.alias === project.main) || byTitle(a, b));
  if (!folders.length) return <div className="project-paper project-empty"><EmptyProject/>{directory.editable && <div className="project-starts">
    <AddFolders {...{ project, directory, csrf }}/><NewNotebookButton {...{ project, directory, csrf, changed }}/>
  </div>}</div>;
  // A project of code only has no pages yet.
  const first = directory.editable && !directory.failed && folders.every(folder => folder.there && !folder.notebook) && <NewNotebookButton {...{ project, directory, csrf, changed }}/>;
  const caption = (folder: Folder) => <FolderCaption {...{ folder, project, directory, csrf }}/>;
  const rows = (folder: Folder) => requests.threads.filter(thread => thread.project === folder.alias);
  const quiet = (folder: Folder) => <div className="project-paper"><div className="project-retry"><Icon name={folder.there ? 'code' : 'folder'}/>{!folder.there && <span>Not available</span>}</div></div>;
  if (folders.length === 1 && folders[0].there) {
    const [folder] = folders;
    return <div className="project-only">{caption(folder)}{folder.notebook ? <NotebookCards folder={folder.alias} directory={directory}/> : <Finished rows={rows(folder)} main={folder.alias}/>}{first}</div>;
  }
  return <div className="project-pages">
    {folders.map(folder => <div key={folder.alias} className="project-card" data-kind={folder.notebook ? 'notebook' : 'code'}>
      {caption(folder)}
      {!folder.there ? quiet(folder) : folder.notebook ? <NotebookPaper folder={folder} directory={directory}/>
        : rows(folder).some(row => requestStatus(row).key === 'done') ? <Finished rows={rows(folder)} main={folder.alias} most={3}/>
        : requests.state === 'loading' ? <div className="project-paper"><LoadingRows/></div> : quiet(folder)}
    </div>)}
    {first}
  </div>;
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

type Props = { directory: Directory; role: string; csrf: string; changed: () => void; onNewRequest: (folder: string, folders: string[]) => void };
export function ProjectPage(props: Props) {
  const { directory } = props;
  const project = directory.current;
  const heading = <span className="sr-only">Project</span>;
  const unread = useReadAgain(directory);
  useAnnounce(!project && !directory.waiting && !directory.unread && 'Not available', 'assertive');
  if (directory.waiting) return <Page id="project" title={heading}><LoadingRows/></Page>;
  if (directory.unread) return <Page id="project" title={heading}>{unread}</Page>;
  if (!project) return <Page id="project" title="Not available"><a href="#everything">Everything</a></Page>;
  return <ProjectContents {...props} project={project} unread={unread}/>;
}

function rank(thread: Thread) {
  const { key } = requestStatus(thread);
  return key === 'needs_you' ? 0 : key === 'review' ? 1 : 2;
}

const phoneRequests = 4;

function ProjectContents({ directory, role, csrf, changed, project, unread, onNewRequest }: Props & { project: NonNullable<Directory['current']>; unread: ReactNode }) {
  const { main, name, folders, mark, stored } = project;
  const editable = !!stored && directory.editable;
  // A request starts in the folder this person used last here, else in the main one, else in the first.
  const { recent } = useRecentFolders();
  const there = stored ? folders.filter(alias => directory.folderOf(alias).there) : folders;
  const start = recent.find(alias => there.includes(alias)) ?? (there.includes(main) ? main : there[0]);
  const newRequest = start ? () => onNewRequest(start, folders) : undefined;
  const [renaming, setRenaming] = useState(false);
  const [problem, setProblem] = useState('');
  useAnnounce(problem, 'assertive');
  const requests = useRequests(role, directory.version);
  const phone = useNarrowScreen(phoneLayout);
  const [expanded, setExpanded] = useState(false);
  const list = useRef<HTMLElement>(null);
  useLayoutEffect(() => { if (expanded) list.current?.querySelectorAll('a')[phoneRequests]?.focus(); }, [expanded]);
  const rows = requests.threads.filter(thread => folders.includes(thread.project ?? ''));
  const open = rows.filter(row => requestStatus(row).key !== 'done').sort((a, b) => rank(a) - rank(b) || Date.parse(b.updated_at) - Date.parse(a.updated_at));
  const collapsed = phone && !expanded && open.length >= phoneRequests + 2;
  const error = requests.state === 'failed' ? requestsFailure : requests.state === 'partial' ? 'Some requests could not be loaded. This list is not complete.' : '';
  const retry = useRetryFocus(error, requests.pending, requests.retry, '.project-requests a, .project-code a');
  const retryList = useRetryFocus(directory.failed ? 'Notebooks unavailable. Try again.' : '', directory.pending, directory.retry, '.project-caption a, .project-open');
  useAnnounce(requests.state === 'loading' && 'Loading requests', 'polite', 1000);
  return <Page id="project" className={'project-page' + (stored ? ' project-made' : '')}
    title={editable ? <ProjectName {...{ project: stored, directory, csrf, setProblem }} editing={renaming} setEditing={setRenaming}/> : name}
    back={editable ? <ProjectPicture {...{ project: stored, directory, csrf }}/> : <ProjectMark mark={mark}/>}
    tools={<>
      {!!folders.length && !renaming && <IconLink icon="search" label="Search this project"
        href={'#everything?' + new URLSearchParams(stored ? { group: stored.id } : { project: main })}/>}
      {editable && <ProjectMenu {...{ project: stored, directory, csrf }} rename={() => setRenaming(true)}/>}
      {editable && folders.length > 0 ? <ProjectAdd {...{ project: stored, directory, csrf, changed, newRequest }}/>
        : newRequest && <IconButton icon="plus" className="project-new" label="New request" onClick={newRequest}/>}
    </>}
    count={!main ? undefined : role === 'operator' ? <People main={main} csrf={csrf} changed={changed}/> : <ProjectLock name={main}/>}
    problem={problem} messages={unread}>
    <div className="project-desk">
      <aside aria-label="Project activity">
        <ProjectGoals folders={folders} version={directory.version}/>
        {error && <ListError message={error} pending={requests.pending} retry={retry}/>}
        {requests.state === 'loading' && <LoadingRows/>}
        {!!open.length && <section className="project-requests" ref={list} aria-label="Open requests">
          <h2>Requests</h2>
          {(collapsed ? open.slice(0, phoneRequests) : open).map(thread => <RequestRow key={thread.id} thread={thread}/>)}
          {collapsed && <button className="quiet" onClick={() => setExpanded(true)}>Show all</button>}
        </section>}
        {stored && !open.length && requests.state === 'done' && newRequest && <button type="button" className="project-start" onClick={newRequest}>New request</button>}
      </aside>
      {directory.loading ? <LoadingRows/> : stored ? <div className="project-folders">
        {directory.failed && <ListError message="Notebooks unavailable." pending={directory.pending} retry={retryList}/>}
        <FolderCards {...{ project: stored, requests, directory, csrf, changed }}/>
      </div> : directory.failed ? <ListError message="Notebooks unavailable." pending={directory.pending} retry={retryList}/>
        : 'notebook' in mark && mark.notebook ? <NotebookCards folder={main} directory={directory}/>
        : <Finished rows={rows} main={main}/>}
    </div>
  </Page>;
}

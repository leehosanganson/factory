import { useEffect, useState } from 'react';
import { useAnnounce } from './announcer';
import { api } from './api';
import { phoneLayout, type ShellPage } from './app-shell';
import { Face } from './face';
import { practiceProject } from './first-request';
import type { GoalListItem } from './goals';
import { Icon, IconButton } from './icons';
import { Markdown } from './markdown';
import { NotebookError, readNotebooksOnce, type NotebookSummary, type PageInfo, type PageList } from './notebook-api';
import { notebookHref, pageHref } from './notebook-links';
import { ListError, LoadingRows, Page } from './page';
import { useNarrowScreen } from './phone-fold';
import { ProjectLock } from './project-lock';
import { ProjectPeopleButton, useProjectAccess } from './project-people';
import { previewLoad, usePreview, type PreviewCache } from './project-preview';
import { requestsFailure, useRequests } from './resource-loads';
import { requestStatus } from './status';
import { type Thread, threadLabel } from './thread-card';
import { DueLine } from './thread-due-date';
import './project-page.css';

// Only session aliases can become destinations. Notebook metadata supplies display names, never access.
export function useProjects(names: string[], folders: string[], session: string, active: string) {
  const [attempt, setAttempt] = useState(0);
  const [result, setResult] = useState<{ session: string; list: NotebookSummary[] | null; cache: PreviewCache }>();
  const [recent, setRecent] = useState<string[]>([]);
  const cache = result?.session === session ? result.cache : undefined;
  const retry = () => setAttempt(value => value + 1);
  const hasFolders = folders.length > 0;
  useEffect(() => {
    if (!session || !hasFolders) return;
    const controller = new AbortController();
    const timer = window.setTimeout(() => controller.abort(), 15000);
    let live = true;
    readNotebooksOnce(controller.signal).catch(() => null).then(list => {
      window.clearTimeout(timer);
      if (live) setResult({ session, list, cache: new Map() });
    });
    return () => { live = false; window.clearTimeout(timer); controller.abort(); };
  }, [session, hasFolders, attempt]);
  useEffect(() => { setRecent([]); }, [session]);
  useEffect(() => {
    if (!active || !session) return;
    let since = Date.now();
    const refresh = () => {
      if (!document.hidden && Date.now() - since >= 60000) { since = Date.now(); retry(); }
    };
    window.addEventListener('focus', refresh);
    document.addEventListener('visibilitychange', refresh);
    return () => {
      window.removeEventListener('focus', refresh);
      document.removeEventListener('visibilitychange', refresh);
    };
  }, [active, session]);
  const list = result?.session === session ? result.list : undefined;
  const titles = new Map(list?.map(item => [item.name, item.title]));
  const projects = names.filter(alias => alias !== practiceProject).map(main => ({
    main, folders: [main], name: titles.get(main) || main, href: '#project/folder/' + encodeURIComponent(main),
  }));
  const current = projects.find(item => item.href === active);
  const selected = current?.href;
  useEffect(() => {
    if (selected) setRecent(prev => [selected, ...prev.filter(item => item !== selected)].slice(0, 6));
  }, [selected, session]);
  const order = [selected, ...recent];
  const rank = (href: string) => order.includes(href) ? order.indexOf(href) : order.length;
  projects.sort((a, b) => rank(a.href) - rank(b.href) || a.name.localeCompare(b.name, undefined, { numeric: true }));
  const links: ShellPage[] = projects.map(item => [item.href, item.name]);
  const folder = current && folders.includes(current.main);
  return { links, current, cache, retry, version: attempt, notebook: current && titles.has(current.main),
    loading: folder && list === undefined, failed: folder && list === null };
}

function People({ main, csrf, changed }: { main: string; csrf: string; changed: () => void }) {
  const { access, read } = useProjectAccess(csrf, main);
  const project = access?.projects.find(item => item.project === main);
  return access && project ? <ProjectPeopleButton project={project} access={access} csrf={csrf} read={read} changed={changed}/> : <ProjectLock name={main}/>;
}

function ProjectGoals({ main }: { main: string }) {
  const [goals, setGoals] = useState<GoalListItem[]>();
  const [failed, setFailed] = useState(false);
  const [attempt, setAttempt] = useState(0);
  useEffect(() => {
    const controller = new AbortController();
    const { signal } = controller;
    setFailed(false);
    api<{ goals: GoalListItem[] }>(`/v1/goals?project=${encodeURIComponent(main)}`, { signal })
      .then(value => { if (!signal.aborted) setGoals((value.goals ?? []).filter(goal => !goal.closed && goal.project === main)); })
      .catch(() => { if (!signal.aborted) setFailed(true); });
    return () => controller.abort();
  }, [attempt, main]);
  const error = 'Goals could not be loaded.';
  useAnnounce(failed && error, 'assertive');
  if (failed) return <ListError message={error} retry={() => setAttempt(value => value + 1)}/>;
  if (!goals?.length) return null;
  return <section aria-label="Open goals" className="project-goals">{goals.map(goal => <div key={goal.id}>
    <div className="project-row"><Icon name="goal"/><a href={`#goal/${encodeURIComponent(goal.id)}`}>{goal.name}</a></div>
    <div className="goal-progress"><span>{goal.progress.done} of {goal.progress.total} done</span>
      <progress aria-label={goal.name} value={goal.progress.done} max={goal.progress.total || 1}/>
    </div>
    {goal.due_date && <DueLine due={goal.due_date} done={false} showYear={!goal.due_date.startsWith(`${new Date().getFullYear()}-`)}/>}
  </div>)}</section>;
}

function RequestRow({ thread }: { thread: Thread }) {
  const status = requestStatus(thread);
  return <div className="project-row">
    <span role="img" aria-label={status.word} title={status.word} className={`project-mark ${status.tone}`}><Icon name={status.key === 'needs_you' ? 'warning' : status.icon}/></span>
    <a href={`#request/${encodeURIComponent(thread.id)}`}><span className="two-lines">{threadLabel(thread)}</span></a>
    {thread.assigned_agent ? <Face name={thread.assigned_agent} agent/> : thread.owner && <Face name={thread.owner_name || thread.owner}/>}
  </div>;
}

function PageCard({ folder, page, cache }: { folder: string; page: PageInfo; cache: PreviewCache }) {
  const { target, failed, text, retry } = usePreview(folder, page, cache);
  const title = page.title || page.file;
  useAnnounce(failed && `Could not preview ${title}. Try again.`, 'assertive');
  return <div ref={target} className="project-card">
    <div className="project-paper">
      {failed ? <div className="project-retry" data-message="error"><Icon name="warning"/><IconButton icon="refresh" label={`Retry preview of ${title}`} onClick={retry}/></div>
        : text === undefined ? <LoadingRows/> : <div inert><Markdown source={text} shift={1} skipTitle={title}/></div>}
    </div>
    <div className="project-caption"><Icon name="page"/><a href={pageHref(folder, page.file)}>{title}</a></div>
  </div>;
}

function NotebookCards({ folder, cache }: { folder: string; cache: PreviewCache }) {
  const [pages, setPages] = useState<PageInfo[]>();
  const [error, setError] = useState('');
  const [attempt, setAttempt] = useState(0);
  useEffect(() => {
    const controller = new AbortController();
    const { signal } = controller;
    setError('');
    previewLoad<PageList>(`/${encodeURIComponent(folder)}/pages`, signal).then(value => {
      if (!signal.aborted) setPages((value.pages ?? []).sort((a, b) => Date.parse(b.updated_at) - Date.parse(a.updated_at)).slice(0, 6));
    }).catch(reason => {
      if (!signal.aborted) setError(reason instanceof NotebookError && reason.code === 'not_found' ? 'Not available' : 'Notebook unavailable.');
    });
    return () => controller.abort();
  }, [folder, attempt]);
  useAnnounce(error, 'assertive');
  useAnnounce(!pages && !error && 'Loading pages', 'polite', 1000);
  const link = <a className="project-open" href={notebookHref(folder)}>Open notebook</a>;
  return <div className="project-pages">
    {error ? <div className="project-paper project-empty" data-message="error"><Icon name="book"/>{error === 'Not available' && folder}<span>{error}</span>
      <IconButton icon="refresh" label="Retry notebook" onClick={() => setAttempt(value => value + 1)}/></div>
      : !pages ? <div className="project-paper"><LoadingRows/></div>
      : pages.length === 0 ? <div className="project-paper project-empty"><Icon name="book"/><span>No pages yet.</span>{link}</div>
      : pages.map(page => <PageCard key={page.file} folder={folder} page={page} cache={cache}/>)}
    {pages && pages.length > 0 && link}
  </div>;
}

type Props = { directory: ReturnType<typeof useProjects>; role: string; csrf: string; changed: () => void };
export function ProjectPage(props: Props) {
  const project = props.directory.current;
  if (!project) return <Page id="project" title="Not available"><a href="#everything">Everything</a></Page>;
  return <ProjectContents {...props} project={project}/>;
}

function ProjectContents({ directory, role, csrf, changed, project }: Props & { project: NonNullable<Props['directory']['current']> }) {
  const { main, name, folders } = project;
  const requests = useRequests(role);
  const phone = useNarrowScreen(phoneLayout);
  const [expanded, setExpanded] = useState(false);
  const rows = requests.threads.filter(thread => folders.includes(thread.project ?? '')).sort((a, b) => Date.parse(b.updated_at) - Date.parse(a.updated_at));
  const open = rows.filter(row => requestStatus(row).key !== 'done');
  const error = requests.state === 'failed' ? requestsFailure : requests.state === 'partial' ? 'Some requests could not be loaded. This list is not complete.' : '';
  useAnnounce(error, 'assertive');
  useAnnounce(requests.state === 'loading' && 'Loading requests', 'polite', 1000);
  useAnnounce(directory.failed && 'Notebooks unavailable. Try again.', 'assertive');
  return <Page id="project" className="project-page" title={name}
    back={<span className="project-letter" aria-hidden="true">{[...name][0].toUpperCase()}</span>}
    count={role === 'operator' ? <People main={main} csrf={csrf} changed={changed}/> : <ProjectLock name={main}/>}>
    <div className="project-desk">
      <aside aria-label="Project activity">
        <ProjectGoals main={main}/>
        {error && <ListError message={error} retry={requests.retry}/>}
        {requests.state === 'loading' && <LoadingRows/>}
        {!!open.length && <section aria-label="Open requests">
          {(phone && !expanded ? open.slice(0, 3) : open).map(thread => <RequestRow key={thread.id} thread={thread}/>)}
          {phone && !expanded && open.length > 3 && <button className="quiet" onClick={() => setExpanded(true)}>Show all</button>}
        </section>}
      </aside>
      {directory.loading ? <LoadingRows/> : directory.failed ? <ListError message="Notebooks unavailable." retry={directory.retry}/>
        : directory.notebook && directory.cache ? <NotebookCards folder={main} cache={directory.cache}/>
        : <div className="project-paper project-code"><h2><Icon name="code"/>{name}</h2>
          {rows[0] && <RequestRow thread={rows[0]}/>}
        </div>}
    </div>
  </Page>;
}

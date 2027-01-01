import { useContext, useEffect, useMemo, useRef, useState, type FormEvent, type KeyboardEvent } from 'react';
import { useAnnounce } from './announcer';
import { notebookLoad, notebookLoadsAtOnce, useRequests } from './resource-loads';
import { Face } from './face';
import { Icon, IconButton, type IconName } from './icons';
import { describeSchedule, onReaderClock } from './schedule-rules';
import { LoadingRows, Page } from './page';
import { FolderName, type FolderLabel } from './folder-names';
import type { useProjects } from './project-directory';
import { Select, type Look } from './select';
import { personWorking, requestStatus, type Status, type StatusKey } from './status';
import { threadLabel, type Thread } from './thread-card';
import { findPages, NotebookError, type NotebookSummary, type PageInfo, type PageList, type PageResult, type PageSearch } from './notebook-api';
import { notebookHref, pageHref } from './notebook-links';
import { NewPage } from './notebooks';
import { useProjectAssets } from './asset-data';
import { assetHref, assetID, pictureHref } from './asset-links';
import { createNotebook, notebookAssets, scheduleHref } from './route';
import { NewNotebook, noteNotebook, ProjectAdd, useNewNote } from './project-add';
import { ProjectLock } from './project-lock';
import { pageTypes, typeOf, type PageType } from './page-types';
import { BookContents } from './book-contents';
import { api } from './api';
import type { ScheduleDefinition } from './schedule-sheet';
import { ProjectSourceContext } from './project-source';
import { ProjectPictureMark } from './project-pictures';
import { StateMark } from './status';
import { Updated } from './updated';
import { follow, noteNews, orderedReads, scheduleNews } from './asset-news';
import { Excerpt } from './project-parts';
import { usePreview, type ObservePreview, type PreviewCache } from './project-preview';
import { ProjectUser } from './repository-field';
import { Picture, PictureViewer } from './picture';
import './everything.css';

// The Assets page: every request the person may see, every notebook and every notebook page in one list. Search,
// the project or the folder, and the kind live in the address, so a link or Back brings the same view back. Each source loads on its
// own: requests never wait for notebooks, and a source that cannot be read says so instead of looking complete.

type RowKind = 'request' | 'notebook' | 'page' | 'schedule' | 'code' | 'file' | 'app';
export type Kind = 'all' | RowKind | PageType;
// project is the alias of one folder, as links have always said it. group is the ID of a project people made.
export type Address = { q: string; project: string; group: string; kind: Kind };
const rowWords: Record<RowKind, string> = { request: 'Ticket', notebook: 'Notes', page: 'Page', schedule: 'Schedule', file: 'File', code: 'Code', app: 'App' };
const rowIcons: Record<RowKind, IconName> = { request: 'checkCircle', notebook: 'book', page: 'page', schedule: 'clock', file: 'picture', code: 'code', app: 'monitor' };
const kinds = [
  { value: 'all', many: 'All', icon: 'everything' },
  ...pageTypes,
  { value: 'request', many: 'Tickets' },
  { value: 'schedule', many: 'Schedules' },
  { value: 'file', many: 'Files' },
  { value: 'code', many: 'Code' },
  { value: 'app', many: 'Apps' },
] as const;
export const statusIcons: Record<StatusKey, IconName> = { todo: 'todo', needs_you: 'bubble', working: 'progress', queued: 'clock', review: 'eye', done: 'checkCircle', stopped: 'stop', failed: 'failed' };
const requestsFailure = 'Tickets could not be loaded.';
const pageSize = 100;
const searchPauseMs = 250;
const searchLimit = 200;
export function readAddress(hash: string): Address {
  const params = new URLSearchParams(hash.split('?')[1] ?? '');
  const kind = params.get('kind') as Kind;
  const project = params.get('project') ?? '';
  return { q: params.get('q') ?? '', project, group: project ? '' : params.get('group') ?? '', kind: kind === 'page' || kind === 'notebook' || kinds.some(option => option.value === kind) ? kind : 'all' };
}

// The menu holds projects and folders, so each value is the part of the address it sets.
const projectValue = (id: string) => 'group=' + encodeURIComponent(id);
const folderValue = (alias: string) => 'project=' + encodeURIComponent(alias);

// openAddress moves to another view of the page. A filter is a history entry, so Back returns to the last view; typing replaces the entry instead.
function openAddress(next: Address, replace = false) {
  const params = new URLSearchParams();
  if (next.q) params.set('q', next.q);
  if (next.project) params.set('project', next.project);
  else if (next.group) params.set('group', next.group);
  if (next.kind !== 'all') params.set('kind', next.kind);
  const query = params.toString();
  const target = '#everything' + (query ? '?' + query : '');
  if (window.location.hash === target) return;
  // Search text replaces the address, so Back does not step through half-typed words; kinds and projects add an entry.
  if (replace) window.location.replace(target);
  else window.location.hash = target;
}

type NotebookPages = { pages: PageInfo[]; pictures?: PageList['pictures']; truncated: boolean; failed: boolean };
type NotebookLoad = { list?: NotebookSummary[]; listFailed: boolean; pending: boolean; pages: Record<string, NotebookPages>; retry: () => void };

// useNotebooks reads the notebook list, then each notebook's pages, three at a time. A notebook whose pages cannot be read
// is marked failed and the rest still show. It reads again when the session's folders change.
function useNotebooks(folders: string): NotebookLoad {
  const [list, setList] = useState<NotebookSummary[]>();
  const [listFailed, setListFailed] = useState(false);
  const [pending, setPending] = useState(true);
  const [pages, setPages] = useState<Record<string, NotebookPages>>({});
  const [attempt, setAttempt] = useState(0);
  useEffect(() => {
    const controller = new AbortController();
    const { signal } = controller;
    setList(undefined);
    setListFailed(false);
    setPending(true);
    setPages({});
    const start = orderedReads();
    let stop = () => {};
    const removed = new Set<string>();
    async function load(name: string, refresh: boolean) {
      if (removed.has(name)) return;
      const current = start(name);
      let state: NotebookPages;
      let keep = false;
      try {
        const value = await notebookLoad<PageList>(`/${encodeURIComponent(name)}/pages`, signal);
        state = { pages: value.pages ?? [], pictures: value.pictures, truncated: value.truncated, failed: false };
      } catch (error) {
        // Keep what a read showed after a transient failure, but not if access was taken away.
        if (error instanceof NotebookError && error.code === 'not_found') {
          if (signal.aborted || !current()) return;
          removed.add(name);
          setList(previous => previous?.filter(book => book.name !== name));
          setPages(previous => {
            const next = { ...previous };
            delete next[name];
            return next;
          });
          return;
        }
        keep = refresh;
        state = { pages: [], truncated: false, failed: true };
      }
      if (!signal.aborted && current()) setPages(previous => keep && previous[name] ? previous : { ...previous, [name]: state });
    }
    (async () => {
      let notebooks: NotebookSummary[];
      try {
        notebooks = (await notebookLoad<{ notebooks: NotebookSummary[] }>('', signal)).notebooks ?? [];
      } catch {
        if (!signal.aborted) { setListFailed(true); setPending(false); }
        return;
      }
      if (signal.aborted) return;
      setList(notebooks);
      stop = follow(noteNews, async names => {
        for (const { name } of notebooks) {
          if (signal.aborted) return;
          if (!names || names.includes(name)) await load(name, true);
        }
      });
      let next = 0;
      const readNext = async () => {
        while (next < notebooks.length && !signal.aborted) await load(notebooks[next++].name, false);
      };
      await Promise.all(Array.from({ length: Math.min(notebookLoadsAtOnce, notebooks.length) }, readNext));
      if (!signal.aborted) setPending(false);
    })();
    return () => { stop(); controller.abort(); };
  }, [attempt, folders]);
  return { list, listFailed, pending, pages, retry: () => setAttempt((value) => value + 1) };
}

type Directory = ReturnType<typeof useProjects>;
type SearchLoad = { results: PageResult[]; truncated: boolean; searching: boolean; failed: boolean; retry: () => void };

// usePageSearch asks for the pages whose text matches, the same search Ctrl+K makes. An answer for an older search is
// never shown for the current one, even if only the list of accessible notebooks changed.
function usePageSearch(term: string, list: NotebookSummary[] | undefined): SearchLoad {
  const tooLong = [...term].length > searchLimit;
  const [answer, setAnswer] = useState<PageSearch & { q: string; list: NotebookSummary[] }>();
  const [failedFor, setFailedFor] = useState('');
  const [attempt, setAttempt] = useState(0);
  useEffect(() => {
    if (!term || tooLong || !list) return;
    const controller = new AbortController();
    const timer = window.setTimeout(() => {
      findPages<PageSearch>('/search?' + new URLSearchParams({ q: term }), controller.signal)
        .then((data) => {
          if (controller.signal.aborted) return;
          const visible = new Set(list.map(book => book.name));
          setAnswer({ q: term, list, results: (data.results ?? []).filter(hit => visible.has(hit.notebook)), truncated: data.truncated });
          setFailedFor('');
        })
        .catch(() => { if (!controller.signal.aborted) setFailedFor(term); });
    }, searchPauseMs);
    return () => { window.clearTimeout(timer); controller.abort(); };
  }, [term, tooLong, attempt, list]);
  const done = !!term && answer?.q === term && answer.list === list;
  return {
    results: done ? answer.results : [],
    truncated: done && answer.truncated,
    searching: !!term && !!list && !tooLong && !done && failedFor !== term,
    failed: !!term && !tooLong && failedFor === term,
    retry: () => { setFailedFor(''); setAttempt((value) => value + 1); },
  };
}

type Row = {
  key: string; assetID?: string; kind: RowKind; title: string; project: string; label: FolderLabel; updated: number; updatedBy?: string; href: string; rank: number;
  page?: PageInfo; contents?: PageInfo[]; count?: string; picture?: string; preview?: string;
  status?: Status; started?: boolean; agent?: string; owner?: string; textMatch: boolean; type?: string;
};

// buildRows turns each source into rows. A folder is named by its notebook's title when the notebook list has it, and by
// its alias otherwise, after the project it is in. Only what the person may see reaches here: the Worker and the request listings already apply that.
function buildRows(threads: Thread[], list: NotebookSummary[] | undefined, pages: Record<string, NotebookPages>, results: PageResult[], nameOf: Directory['nameOf']): Row[] {
  const titles = new Map((list ?? []).map((notebook) => [notebook.name, notebook.title || notebook.name]));
  const seen = new Set<string>();
  const repeated = new Set<string>();
  for (const [alias, title] of titles) {
    const { text } = nameOf(alias, title);
    if (seen.has(text)) repeated.add(text);
    seen.add(text);
  }
  const labelOf = (project: string) => {
    const label = nameOf(project, titles.get(project));
    if (!repeated.has(label.text)) return label;
    return { ...label, folder: label.folder + ' (' + project + ')', text: label.text + ' (' + project + ')' };
  };
  const textHits = new Map(results.map(result => ['page:' + result.notebook + '/' + result.file, result.snippet]));
  const rows: Row[] = [];
  for (const thread of threads) {
    const status = requestStatus(thread);
    const project = thread.project ?? '';
    rows.push({
      key: `request:${thread.id}`, assetID: thread.asset_id, kind: 'request', title: threadLabel(thread), project, label: labelOf(project),
      updated: Date.parse(thread.updated_at) || 0, updatedBy: thread.updated_by, href: `#request/${encodeURIComponent(thread.id)}`,
      rank: status.key === 'needs_you' ? 0 : status.key === 'review' ? 1 : 2, status, started: personWorking(thread),
      preview: thread.question || (thread.task !== threadLabel(thread) ? thread.task : undefined),
      agent: thread.assigned_agent || undefined, owner: thread.owner ? thread.owner_name || thread.owner : undefined, textMatch: false,
    });
  }
  for (const notebook of list ?? []) {
    const book = pages[notebook.name];
    const loaded = book?.pages ?? [];
    const latest = [...loaded, ...book?.pictures ?? []].reduce((most, item) => Math.max(most, Date.parse(item.updated_at ?? '') || 0), 0);
    rows.push({
      key: `notebook:${notebook.name}`, kind: 'notebook', title: notebook.title || notebook.name, project: notebook.name, label: labelOf(notebook.name),
      picture: book?.pictures?.[0]?.file, contents: loaded.slice(0, 3),
      count: book && !book.failed ? String(loaded.length) + (book.truncated ? '+' : '') : undefined,
      updated: latest, href: notebookHref(notebook.name), rank: 2, textMatch: false,
    });
  }
  const keys = new Set<string>();
  for (const [name, state] of Object.entries(pages)) {
    for (const { file, asset_id, updated_at } of state.pictures ?? []) {
      rows.push({ key: 'file:' + name + '/' + file, assetID: asset_id, kind: 'file', title: file, project: name, label: labelOf(name), updated: Date.parse(updated_at ?? '') || 0,
        picture: file, href: pictureHref(name, file), rank: 2, textMatch: false });
    }
    for (const page of state.pages) {
      const key = `page:${name}/${page.file}`;
      const updated = Date.parse(page.updated_at) || 0;
      keys.add(key);
      rows.push({
        key, assetID: page.asset_id, kind: 'page', title: page.title || page.file, project: name, label: labelOf(name), updated,
        page, preview: textHits.get(key), href: pageHref(name, page.file), rank: 2, textMatch: textHits.has(key), type: page.type,
      });
    }
  }
  for (const result of results) {
    const key = `page:${result.notebook}/${result.file}`;
    if (keys.has(key)) continue;
    keys.add(key);
    rows.push({
      key, assetID: result.asset_id, kind: 'page', title: result.title || result.file, project: result.notebook, label: labelOf(result.notebook),
      updated: Date.parse(result.updated_at ?? '') || 0, preview: result.snippet, href: pageHref(result.notebook, result.file), rank: 2, textMatch: true, type: result.type,
    });
  }
  return rows;
}

function composeOrder(memory: { view: string; keys: string[] }, view: string, sorted: Row[], hold: boolean): string[] {
  const sortedKeys = sorted.map((row) => row.key);
  if (!hold || memory.view !== view) return sortedKeys;
  // While rows are still arriving or one has focus, rows already shown keep their places and new ones go after them.
  const present = new Set(sortedKeys);
  const kept = memory.keys.filter((key) => present.has(key));
  const known = new Set(kept);
  return [...kept, ...sortedKeys.filter((key) => !known.has(key))];
}

function useRowOrder(view: string, sorted: Row[], hold: boolean): Row[] {
  const [memory, setMemory] = useState<{ view: string; keys: string[] }>({ view: '', keys: [] });
  const keys = composeOrder(memory, view, sorted, hold);
  useEffect(() => {
    if (memory.view !== view || memory.keys.join('\n') !== keys.join('\n')) setMemory({ view, keys });
  }, [memory, view, keys]);
  const byKey = new Map(sorted.map((row) => [row.key, row]));
  return keys.flatMap((key) => byKey.get(key) ?? []);
}

// Match marks the first place in title that holds term. It compares letter by letter, because a letter can be longer in
// lower case ("İ"), which would move the mark.
function Match({ title, term }: { title: string; term: string }) {
  const wanted = term.toLocaleLowerCase();
  const letters = [...title];
  const lower = letters.map(letter => letter.toLocaleLowerCase());
  const start = lower.join('').indexOf(wanted);
  if (!wanted || start < 0) return title;
  let from = 0;
  let at = 0;
  while (at + lower[from].length <= start) at += lower[from++].length;
  let to = from;
  while (at < start + wanted.length) at += lower[to++].length;
  return <>{letters.slice(0, from).join('')}<mark>{letters.slice(from, to).join('')}</mark>{letters.slice(to).join('')}</>;
}

function useAssetView() {
  const user = useContext(ProjectUser);
  const key = user && 'factory.assets.view.' + user;
  const [cards, setCards] = useState(() => {
    try { return !!key && localStorage.getItem(key) === 'cards'; } catch { return false; }
  });
  return [cards, () => {
    setCards(!cards);
    try { if (key) localStorage.setItem(key, cards ? 'rows' : 'cards'); } catch { /* Storage is optional. */ }
  }] as const;
}

// Separate observers fire in arbitrary order. Queue one viewport batch in reading order.
const previews = new Map<Element, (entry: IntersectionObserverEntry) => void>();
let viewport: IntersectionObserver | undefined;
const observeCards: ObservePreview = (element, notify) => {
  viewport ??= new IntersectionObserver(entries => {
    entries.sort((a, b) => a.boundingClientRect.top - b.boundingClientRect.top || a.boundingClientRect.left - b.boundingClientRect.left);
    for (const entry of entries) previews.get(entry.target)?.(entry);
  });
  previews.set(element, notify);
  viewport.observe(element);
  return () => {
    viewport?.unobserve(element);
    previews.delete(element);
  };
};

function PagePreview({ folder, page, cache }: { folder: string; page: PageInfo; cache: PreviewCache }) {
  const { target, text, failed } = usePreview(folder, page, cache, 2, observeCards);
  return <div className="canvas-text" data-waiting={text === undefined && !failed || undefined} ref={target}>{text && <Excerpt text={text} title={page.title}/>}</div>;
}

// EverythingRow shows one mark: a request's status, or a notebook's or page's kind. A folder that only repeats the
// row's title is left out, so a notebook does not name itself twice and shows just its project. A limited
// folder shows its lock beside its name, which for a notebook is the title. The ID is marked when it is what was searched.
function EverythingRow({ row, gap, term, wantedID, scoped, cache }: { wantedID: string; cache?: PreviewCache; row: Row; gap: boolean; term: string; scoped: boolean }) {
  const type = row.kind === 'page' ? typeOf(row.type) : undefined;
  const kind = type?.name ?? rowWords[row.kind];
  const { folder, project } = row.label;
  const own = scoped || !folder || (row.kind === 'notebook' && folder === row.title);
  const name = row.status ? `${kind}: ${row.status.word}` : kind;
  const caption = <>
    {row.status
      ? <span className="every-mark" role="img" aria-label={name} title={name} data-tone={row.status.tone}><StateMark state={row.status.key} still={row.started} /></span>
      : <span className="every-mark" role="img" aria-label={name} title={name}><Icon name={type?.icon ?? rowIcons[row.kind]} /></span>}
    <span className="every-title"><a className="every-link" href={row.href} title={row.title}><Match title={row.title} term={term}/></a>{own && <ProjectLock name={row.project} />}</span>
  </>;
  const details = <>
    {!scoped && (project || !own) && <span className="every-project"><ProjectPictureMark mark={project ? { id: project.id, name: project.name, picture: project.picture } : { id: row.project, notebook: !!row.page || !!row.picture }}/><span className="every-project-name" title={own ? project!.name : row.label.text}>{own ? project!.name : <FolderName label={row.label} />}</span>{!own && <ProjectLock name={row.project} />}</span>}
    {row.assetID && <span className="every-id"><Match title={row.assetID} term={row.assetID === wantedID ? wantedID : ''}/></span>}
    {row.count ? <span className="every-face every-count"><Icon name="page"/>{row.count}<span className="sr-only">{row.count === '1' ? ' page' : ' pages'}</span></span>
      : <span className="every-face">{row.agent ? <Face name={row.agent} agent /> : row.owner ? <Face name={row.owner} /> : null}</span>}
    {row.updated > 0 && <Updated className="every-time" time={new Date(row.updated).toISOString()} by={row.updatedBy}/>}
  </>;
  return <li className={cache ? 'canvas-card asset-card' : gap ? 'every-row every-gap' : 'every-row'} data-kind={row.kind} data-type={type?.value} data-scoped={scoped || undefined} data-priority={row.rank < 2 || undefined}>
    {cache ? <>
      <div className="canvas-caption">{caption}</div>
      {row.status && <span className="asset-status" data-tone={row.status.tone}>{row.status.word}</span>}
      {row.page && !row.preview ? <PagePreview folder={row.project} page={row.page} cache={cache}/> : row.picture ?
        <div className="asset-image" inert><Picture notebook={row.project} address={row.picture} alt=""/></div> :
        row.preview && <div className="asset-sample">{row.preview}</div>}
      {row.contents && <BookContents pages={row.contents}/>}
      <div className="asset-details">{details}</div>
    </> : <>{caption}{details}</>}
  </li>;
}

function moveAsset(event: KeyboardEvent<HTMLUListElement>) {
  if (!event.key.startsWith('Arrow') || event.metaKey || event.ctrlKey || event.altKey) return;
  const list = event.currentTarget;
  const links = [...list.querySelectorAll<HTMLAnchorElement>('.every-link')];
  const current = links.indexOf(event.target as HTMLAnchorElement);
  if (current < 0) return;
  const columns = list.classList.contains('asset-grid') ? getComputedStyle(list).gridTemplateColumns.split(' ').length : 1;
  const step = event.key === 'ArrowDown' ? columns : event.key === 'ArrowUp' ? -columns : event.key === 'ArrowLeft' ? -1 : 1;
  event.preventDefault();
  links[current + step]?.focus();
}

// Only schedule definitions carry the project and task. Read them in small batches.
function useAssetSchedules(enabled: boolean, csrf: string) {
  const [data, setData] = useState<ScheduleDefinition[] | null>();
  const [attempt, retry] = useState(0);
  useEffect(() => {
    if (!enabled) return;
    const controller = new AbortController();
    const { signal } = controller;
    setData(undefined);
    const start = orderedReads();
    let known: ScheduleDefinition[] | undefined;
    async function load() {
      const current = start('schedules');
      try {
        const { schedules = [] } = await api<{ schedules?: { id: string; status: string; updated_at?: string }[] }>('/v1/schedules', { signal }, csrf);
        const active = schedules.filter(item => item.status !== 'removed');
        const values: ScheduleDefinition[] = [];
        for (let i = 0; i < active.length && !signal.aborted && current(); i += 3) {
          values.push(...await Promise.all(active.slice(i, i + 3).map(({ id, updated_at }) =>
            known?.find(item => item.id === id && item.updated_at === updated_at) ?? api<ScheduleDefinition>('/v1/schedules/' + encodeURIComponent(id), { signal }, csrf))));
        }
        if (!signal.aborted && current()) { known = values; setData(values); }
      } catch {
        if (!signal.aborted && current() && !known) setData(null);
      }
    }
    void load();
    const stop = follow(scheduleNews, load);
    return () => { stop(); controller.abort(); };
  }, [enabled, csrf, attempt]);
  return { data, retry: () => retry(n => n + 1) };
}

function EveryError({ message, retry }: { message: string; retry: () => void }) {
  return <p data-message="error" className="list-error every-error"><Icon name="warning" /><span>{message}</span>
    <button type="button" className="secondary" onClick={retry}>Try again</button></p>;
}

// useGroup finds the project of a group= address. One this person cannot see, one that was deleted and one that never was
// are all missing, and only an answer asked for with this address open says so. Until then nothing is shown as filtered.
function useGroup(id: string, { stored, read, refresh }: Directory) {
  const [answered, setAnswered] = useState('');
  useEffect(() => {
    if (!id) return;
    let live = true;
    void refresh().then(() => { if (live) setAnswered(id); });
    return () => { live = false; };
  }, [id, refresh]);
  const project = stored.find((item) => item.id === id);
  const unread = !!id && !project && read === 'failed';
  const missing = !!id && !project && read === 'done' && answered === id;
  return { project, unread, missing, waiting: !!id && !project && !unread && !missing };
}

const projectsFailure = 'Projects could not be loaded.';

export function EverythingPage({ directory, csrf, role, hash, folders, onNewRequest, changed }: { directory: Directory; csrf: string; role: string; hash: string; folders: string; onNewRequest: () => void; changed: () => void }) {
  const [cards, toggle] = useAssetView();
  const [cache] = useState<PreviewCache>(() => new Map());
  const address = useMemo(() => readAddress(hash), [hash]);
  const term = address.q.trim();
  const requests = useRequests(role, undefined, true);
  const notebooks = useNotebooks(folders);
  const params = new URLSearchParams(hash.split('?')[1]);
  const notebook = params.get('notebook') ?? '';
  const picture = notebooks.pages[notebook]?.pictures?.find(item => item.file === params.get('picture'));
  const search = usePageSearch(term, notebooks.list);
  const tooLong = [...term].length > searchLimit;
  const { nameOf, stored, projects, code } = directory;
  const wantedID = assetID(term);
  const group = useGroup(address.group, directory);
  const destinations = useMemo(() => {
    const available = new Set(notebooks.list?.map(book => book.name));
    return projects.flatMap(project => {
      const books = project.folders.filter(alias => available.has(alias));
      return books.length ? [{ ...project, books }] : [];
    }).sort((a, b) => a.name.localeCompare(b.name));
  }, [projects, notebooks.list]);
  // A list narrowed to one project starts the note there or not at all.
  const initial = address.group ? destinations.find(item => item.stored?.id === address.group)
    : address.project ? destinations.find(item => item.folders.includes(address.project))
      : destinations.find(item => item.href === directory.lastOpened) ?? destinations[0];
  const { writing, setWriting, newNote, cancel } = useNewNote(initial?.href);
  const destination = destinations.find(item => item.href === writing);
  const kindBar = useRef<HTMLDivElement>(null);
  useEffect(() => {
    const bar = kindBar.current;
    const selected = bar?.querySelector('button[aria-pressed=true]');
    if (!bar || !selected) return;
    const resize = new ResizeObserver(() => {
      const bounds = bar.getBoundingClientRect();
      const button = selected.getBoundingClientRect();
      if (button.left < bounds.left + 4) bar.scrollLeft += button.left - bounds.left - 4;
      else if (button.right > bounds.right - 4) bar.scrollLeft += button.right - bounds.right + 4;
    });
    resize.observe(bar);
    return () => resize.disconnect();
  }, [address.kind]);
  const startType = pageTypes.find(type => type.value === address.kind)?.value;

  const [draft, setDraft] = useState(address.q);
  const committed = useRef(address.q);
  const current = useRef(address);
  useEffect(() => { current.current = address; });
  // A change from Back or another link sets the field; typing alone does not until the search pauses or Enter is pressed.
  useEffect(() => {
    if (address.q !== committed.current) {
      committed.current = address.q;
      setDraft(address.q);
    }
  }, [address.q]);
  useEffect(() => {
    if (draft.trim() === committed.current) return;
    const timer = window.setTimeout(() => {
      committed.current = draft.trim();
      openAddress({ ...current.current, q: draft.trim() }, true);
    }, searchPauseMs);
    return () => window.clearTimeout(timer);
  }, [draft]);
  function submitSearch(event: FormEvent) {
    event.preventDefault();
    committed.current = draft.trim();
    openAddress({ ...current.current, q: draft.trim() }, true);
  }

  const source = useContext(ProjectSourceContext);
  const { folderOf } = directory;
  const schedules = useAssetSchedules(role === 'operator', csrf);
  const returned = useProjectAssets(address.project || group.project?.folders[0] || '', true);
  const rows = useMemo(() => {
    const items = buildRows(requests.threads, notebooks.list, notebooks.pages, search.results, nameOf);
    for (const file of returned?.assets ?? []) {
      if (file.kind !== 'file') continue;
      items.push({ key: 'returned:' + file.asset_id, assetID: file.asset_id, kind: 'file', project: file.project, label: nameOf(file.project),
        title: file.title, href: assetHref(file), updated: 0, rank: 2, textMatch: false });
    }
    for (const { id, asset_id, task, repository, cron, time_zone, updated_at, updated_by } of schedules.data ?? []) {
      items.push({ key: 'schedule:' + id, assetID: asset_id, kind: 'schedule', project: repository, label: nameOf(repository), title: task,
        preview: describeSchedule(onReaderClock({ cron, time_zone })), href: scheduleHref(id), updated: Date.parse(updated_at ?? '') || 0, updatedBy: updated_by, rank: 2, textMatch: false });
    }
    const codeFolders = new Map(code?.map(item => [item.folder, item]));
    for (const project of projects) {
      for (const alias of project.folders) {
        const link = source?.linkURLs[alias];
        let host = source?.githubAliases.includes(alias) ? 'GitHub' : '';
        if (link) { try { host = new URL(link).hostname; } catch { /* Unknown host. */ } }
        const { asset_id: id, updated_at, updated_by } = codeFolders.get(alias) ?? {};
        if (!host && !updated_at && ((address.kind !== 'code' && (!id || id !== wantedID)) || !notebooks.list || folderOf(alias).notebook || !folderOf(alias).there)) continue;
        items.push({ key: 'code:' + alias, assetID: id, kind: 'code', project: alias, label: nameOf(alias), title: alias,
          preview: host, href: project.href, updatedBy: updated_by, updated: Date.parse(updated_at ?? '') || 0, rank: 2, textMatch: false });
      }
    }
    return items;
  }, [requests.threads, notebooks.list, notebooks.pages, search.results, nameOf, returned, schedules.data, projects, source, address.kind, folderOf, code, wantedID]);
  // The project menu offers the projects people made, then the folder of every row the person can see, before any filter
  // narrows them. A folder in the address that is not in that list still shows as the filter, under the raw value, so the
  // menu never reads All.
  const choices = useMemo(() => {
    const labels = new Map<string, FolderLabel>();
    for (const row of rows) if (row.project) labels.set(row.project, row.label);
    const sorted = [...labels.values()].sort((a, b) => a.text.localeCompare(b.text));
    if (address.project && !labels.has(address.project)) sorted.unshift(nameOf(address.project));
    const looks = new Map<string, Look & { text: string }>();
    for (const { id, name, picture } of [...stored].sort((a, b) => a.name.localeCompare(b.name))) looks.set(projectValue(id), { text: name, mark: { picture, name } });
    const books = new Set(notebooks.list?.map((notebook) => notebook.name));
    // A folder called like its project would read as the project a second time.
    for (const label of sorted) if (label.text !== label.project?.name || label.alias === address.project) looks.set(folderValue(label.alias), { text: label.text, label, mark: notebooks.list ? { notebook: books.has(label.alias) } : undefined });
    return looks;
  }, [rows, address.project, nameOf, stored, notebooks.list]);
  const chosen = address.group ? projectValue(address.group) : address.project && folderValue(address.project);
  const matching = useMemo(() => {
    const needle = term.toLocaleLowerCase();
    return rows
      .filter((row) => (address.kind === 'all' ? !!needle || !row.contents?.length
        : row.kind === address.kind || (row.kind === 'page' && typeOf(row.type).value === address.kind))
        && (!address.project || row.project === address.project)
        && (!address.group || !!group.project?.folders.includes(row.project))
        && (!needle || row.textMatch || (!!wantedID && row.assetID === wantedID) || row.title.toLocaleLowerCase().includes(needle)))
      .sort((a, b) => a.rank - b.rank || b.updated - a.updated || a.title.localeCompare(b.title));
  }, [rows, term, wantedID, address.kind, address.project, address.group, group.project]);
  const waiting = (role === 'operator' && schedules.data === undefined) || requests.state === 'loading' || notebooks.pending || search.searching || group.waiting;
  const viewKey = JSON.stringify([term, address.kind, address.project, address.group]);
  const [focusInside, setFocusInside] = useState(false);
  const [hoverInside, setHoverInside] = useState(false);
  const listRef = useRef<HTMLUListElement>(null);
  // The full order waits while rows arrive, while focus is in the list and while the pointer is over it.
  const visible = useRowOrder(viewKey, matching, waiting || focusInside || hoverInside);

  const [limit, setLimit] = useState(pageSize);
  useEffect(() => { setLimit(pageSize); }, [term, address.kind, address.project, address.group]);
  const shown = visible.slice(0, limit);
  const hasRows = shown.length > 0;
  // A list that empties or leaves the page takes its pointer and focus with it, so neither holds the order afterwards.
  useEffect(() => {
    if (!hasRows) { setFocusInside(false); setHoverInside(false); }
    else if (!listRef.current?.contains(document.activeElement)) setFocusInside(false);
  }, [hasRows, shown.length]);

  const failedNotebooks = Object.entries(notebooks.pages).filter(([, state]) => state.failed).map(([name]) => titleOf(notebooks.list, name));
  const truncatedNotebooks = Object.entries(notebooks.pages).filter(([, state]) => state.truncated).map(([name]) => titleOf(notebooks.list, name));
  const incomplete = schedules.data === null || requests.state === 'partial' || requests.state === 'failed' || notebooks.listFailed || failedNotebooks.length > 0 || search.failed || search.truncated || waiting;
  // A search or a project narrows the list to what it names; a kind alone does not, so an empty kind says nothing yet.
  const narrowed = !!term || !!address.project || !!address.group;
  const emptyWords = group.missing ? 'Not available' : narrowed ? (incomplete ? 'Nothing found in what loaded.' : 'Nothing found.') : (incomplete ? 'Nothing yet in what loaded.' : 'Nothing yet.');
  const showEmpty = shown.length === 0 && !group.unread && (!waiting || group.missing);
  function clearAll() { openAddress({ q: '', project: '', group: '', kind: 'all' }); }
  const [creating, setCreating] = useState(false);
  const newNotebook = () => setCreating(true);
  function closeNotebook() {
    setCreating(false);
    if (window.location.hash === createNotebook) window.location.replace(notebookAssets);
  }
  const emptyAction = ['file', 'code', 'schedule', 'app'].includes(address.kind)
    ? <button type="button" className="secondary" onClick={clearAll}>Clear</button>
    : narrowed && (address.kind !== 'notebook' || term || group.missing)
    ? <button type="button" className="secondary" onClick={clearAll}>Clear</button>
    : address.kind === 'notebook'
      ? <button type="button" className="secondary" onClick={newNotebook}>Start notes</button>
      : startType && newNote
        ? !writing && <button type="button" className="secondary" onClick={newNote}>New note</button>
        : <button type="button" className="secondary" onClick={onNewRequest}>New ticket</button>;
  useAnnounce(requests.state === 'failed' && requestsFailure, 'assertive');
  useAnnounce(group.unread && projectsFailure, 'assertive');
  useAnnounce(showEmpty && emptyWords);
  const loading = waiting && !showEmpty && !group.unread;
  useAnnounce(loading && 'Loading assets', 'polite', 1000);
  useAnnounce(!loading && hasRows && (visible.length === 1 ? '1 asset' : visible.length + ' assets'));

  return <Page id="everything" className="everything-page" title="Assets" tools={<>
    <div className="segments asset-mode" role="group" aria-label="View">
      <IconButton icon="cards" label="Show cards" aria-pressed={cards} onClick={() => !cards && toggle()}/>
      <IconButton icon="bulletList" label="Show rows" aria-pressed={!cards} onClick={() => cards && toggle()}/>
    </div>
    <ProjectAdd label="Add an asset" newRequest={onNewRequest} newNote={newNote} newNotebook={newNotebook}/>
  </>}>
    {picture && <PictureViewer file={picture.file} alt={picture.file} updated={picture.updated_at}
      src={`/ui/api/v1/folder/notebooks/${encodeURIComponent(notebook)}/pictures/${encodeURIComponent(picture.file)}`}
      close={() => window.location.replace('#everything')}/>}
    {(creating || hash === createNotebook) && <NewNotebook directory={directory} csrf={csrf} changed={changed} onClose={closeNotebook}
      initial={address.group || stored.find(item => item.folders.includes(address.project))?.id}/>}
    {writing && <NewPage csrf={csrf} cancel={cancel} startType={startType}
      name={destination && noteNotebook(destination.main, destination.books, alias => notebooks.pages[alias])}
      project={busy => destinations.length > 1 && <Select id="note-project" listboxLabel="Project" triggerLabel="Project" searchable
        value={destination?.href ?? ''} disabled={busy} onChange={event => setWriting(event.target.value)}>
        {destinations.map(item => <option key={item.href} value={item.href}>{item.name}</option>)}
      </Select>}/>}
    <div className="every-tools">
      <form role="search" className="every-search" onSubmit={submitSearch}>
        <Icon name="search" />
        <input type="search" aria-label="Search" placeholder="Search" autoComplete="off" value={draft} onChange={(event) => setDraft(event.target.value)} />
      </form>
      <div className="every-kinds" ref={kindBar} role="group" aria-label="Kind">
        {address.kind === 'notebook' && <button type="button" aria-pressed="true" onClick={() => openAddress({ ...address, kind: 'all' })}>Notes by project</button>}
        {kinds.map(option => {
          const selected = address.kind === option.value || (address.kind === 'page' && 'name' in option);
          return <button type="button" key={option.value} aria-label={option.many} aria-pressed={selected}
            onClick={() => openAddress({ ...address, kind: option.value })}>
            {option.many}
          </button>;
        })}
      </div>
      <div className={`every-project-field${chosen ? ' filtered' : ''}`}>
        <Select searchable={stored.length > 0} listboxLabel="Project" triggerLabel="Project" look={(value) => choices.get(value)} value={chosen}
          onChange={(event) => { const { project, group } = readAddress('?' + event.target.value); openAddress({ ...address, project, group }); }}>
          <option value="">All projects</option>
          {address.group && !group.project && <option value={chosen}>{group.missing ? 'Not available' : 'Project'}</option>}
          {[...choices].map(([value, { text }]) => <option key={value} value={value}>{text}</option>)}
        </Select>
      </div>
    </div>
    {hasRows && <ul ref={listRef} onKeyDown={moveAsset} className={cards ? 'asset-grid' : 'every-list'} aria-label="Assets" onFocus={() => setFocusInside(true)}
      onPointerEnter={() => setHoverInside(true)} onPointerLeave={() => setHoverInside(false)}
      onBlur={(event) => { if (!event.currentTarget.contains(event.relatedTarget as Node | null)) setFocusInside(false); }}>
      {shown.map((row, index) => <EverythingRow cache={cards ? cache : undefined} key={row.key} row={row} term={term} wantedID={wantedID} scoped={!!address.project} gap={index > 0 && shown[index - 1].rank < 2 && row.rank === 2} />)}
    </ul>}
    {/* Loading shows under the rows, so nothing moves under a pointer when it ends. */}
    {loading && <LoadingRows />}
    <div className="every-notes">
      {schedules.data === null && <EveryError message="Schedules could not be loaded." retry={schedules.retry}/>}
      {group.unread && <EveryError message={projectsFailure} retry={() => void directory.refresh()} />}
      {requests.state === 'failed' && <EveryError message={requestsFailure} retry={requests.retry} />}
      {requests.state === 'partial' && <EveryError message="Some tickets could not be loaded. This list is not complete." retry={requests.retry} />}
      {notebooks.listFailed && <EveryError message="Notes could not be read." retry={notebooks.retry} />}
      {!notebooks.listFailed && failedNotebooks.length > 0 && <EveryError message={`Pages of ${failedNotebooks.join(', ')} could not be read.`} retry={notebooks.retry} />}
      {search.failed && <EveryError message="Page text could not be searched." retry={search.retry} />}
      {truncatedNotebooks.length > 0 && <p className="muted" data-message="note">{`More pages than are listed: ${truncatedNotebooks.join(', ')}.`}</p>}
      {tooLong && <p className="muted" data-message="note">Use up to 200 characters to search pages.</p>}
      {search.truncated && <p className="muted" data-message="note">More pages may match. Try a longer search.</p>}
    </div>
    {showEmpty && <div className="empty every-empty" data-message="note"><p>{emptyWords}</p>{emptyAction}</div>}
    {!waiting && visible.length > shown.length && <div className="every-more">
      <span className="muted">{`Showing ${shown.length} of ${visible.length}`}</span>
      <button type="button" className="secondary" onClick={() => setLimit((value) => value + pageSize)}>Show more</button>
    </div>}
  </Page>;
}

function titleOf(list: NotebookSummary[] | undefined, name: string) {
  return list?.find((notebook) => notebook.name === name)?.title || name;
}

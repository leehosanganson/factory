import { useEffect, useMemo, useRef, useState, type FormEvent } from 'react';
import { useAnnounce } from './announcer';
import { api } from './api';
import { Face } from './face';
import { Icon, type IconName } from './icons';
import { LoadingRows, Page } from './page';
import { Select } from './select';
import { requestStatus, statusEntry, type Status, type StatusKey } from './status';
import { threadLabel, type Thread } from './thread-card';
import type { ThreadPage } from './thread-reads';
import { findPages, notebookCall, type NotebookSummary, type PageInfo, type PageList, type PageResult, type PageSearch } from './notebook-api';
import { notebookHref, pageHref } from './notebook-links';
import { ProjectLock } from './project-lock';
import './everything.css';

// The Everything page: every request the person may see, every notebook and every notebook page in one list. Search,
// the project and the kind live in the address, so a link or Back brings the same view back. Each source loads on its
// own: requests never wait for notebooks, and a source that cannot be read says so instead of looking complete.

export type Kind = 'all' | 'request' | 'notebook' | 'page';
export type Address = { q: string; project: string; kind: Kind };
type RowKind = Exclude<Kind, 'all'>;

const kinds: Kind[] = ['all', 'request', 'notebook', 'page'];
const kindWords: Record<Kind, string> = { all: 'All', request: 'Requests', notebook: 'Notebooks', page: 'Pages' };
const rowWords: Record<RowKind, string> = { request: 'Request', notebook: 'Notebook', page: 'Page' };
const rowIcons: Record<RowKind, IconName> = { request: 'checkCircle', notebook: 'book', page: 'page' };
// A needs-you request shows a warning mark here, not the chat-style mark the status table uses elsewhere.
const statusIcons: Record<StatusKey, IconName> = { todo: 'todo', needs_you: 'warning', working: 'progress', queued: 'clock', review: 'eye', done: 'checkCircle', stopped: 'stop', failed: 'failed' };
const pageSize = 100;
const searchPauseMs = 250;
const searchLimit = 200;
const requestPageSize = 100;
// A notebook call that does not answer in time counts as unreadable, so it cannot hold up the rest.
const loadTimeoutMs = 15000;
// Notebook calls share a small queue on the Worker with everyone else, so only three run at once.
const notebookLoadsAtOnce = 3;

// notebookLoad sends one read of a notebook. It is stopped when the page is left, and after the time limit, so a call that
// never answers does not stay open and hold a place in the Worker's queue.
function notebookLoad<T>(path: string, page: AbortSignal): Promise<T> {
  const call = new AbortController();
  const stop = () => call.abort();
  page.addEventListener('abort', stop, { once: true });
  const timer = window.setTimeout(stop, loadTimeoutMs);
  return notebookCall<T>(path, 'GET', '', undefined, undefined, call.signal)
    .catch(() => { throw new Error('not read'); })
    .finally(() => { window.clearTimeout(timer); page.removeEventListener('abort', stop); });
}

export function readAddress(hash: string): Address {
  const params = new URLSearchParams(hash.split('?')[1] ?? '');
  const kind = params.get('kind') as Kind;
  return { q: params.get('q') ?? '', project: params.get('project') ?? '', kind: kinds.includes(kind) ? kind : 'all' };
}

// openAddress moves to another view of the page. A filter is a history entry, so Back returns to the last view; typing replaces the entry instead.
function openAddress(next: Address, replace = false) {
  const params = new URLSearchParams();
  if (next.q) params.set('q', next.q);
  if (next.project) params.set('project', next.project);
  if (next.kind !== 'all') params.set('kind', next.kind);
  const query = params.toString();
  const target = '#everything' + (query ? '?' + query : '');
  if (window.location.hash === target) return;
  // Search text replaces the address, so Back does not step through half-typed words; kinds and projects add an entry.
  if (replace) window.location.replace(target);
  else window.location.hash = target;
}

// shortAge words a time the way a row shows it: minutes, hours, days, then the date.
export function shortAge(time: number, now = Date.now()) {
  const minutes = Math.floor((now - time) / 60000);
  if (minutes < 1) return 'now';
  if (minutes < 60) return `${minutes}m`;
  const hours = Math.floor(minutes / 60);
  if (hours < 24) return `${hours}h`;
  const days = Math.floor(hours / 24);
  if (days < 30) return `${days}d`;
  return new Date(time).toLocaleDateString(undefined, { month: 'short', day: 'numeric', year: 'numeric' });
}

function mergeThreads(previous: Thread[], incoming: Thread[]) {
  const byID = new Map(previous.map((thread) => [thread.id, thread]));
  for (const thread of incoming) byID.set(thread.id, thread);
  return [...byID.values()];
}

const incompleteRequests = 'Factory could not read every request.';
const requestsFailure = 'Requests could not be loaded.';

// readRequests reads one listing of requests page by page, the way the board does. A submitter's own requests are
// paged by cursor; an operator's by sequence. scope=project is the submitter's listing of shared projects.
async function readRequests(submitter: boolean, scope: string, signal: AbortSignal, add: (rows: Thread[]) => void) {
  let cursor = '';
  let before: number | undefined;
  let snapshot: number | undefined;
  for (;;) {
    const query = new URLSearchParams({ limit: String(requestPageSize) });
    if (scope) query.set('scope', scope);
    if (submitter && cursor) query.set('cursor', cursor);
    if (!submitter && before !== undefined) {
      query.set('before_sequence', String(before));
      query.set('snapshot_sequence', String(snapshot));
    }
    const page = await api<ThreadPage>(`/v1/threads?${query}`, { signal });
    add(page.threads ?? []);
    if (!page.has_more) return;
    if (submitter) {
      cursor = page.next_cursor ?? '';
      if (!cursor) throw new Error(incompleteRequests);
    } else {
      if (page.next_sequence === undefined || page.snapshot_sequence === undefined) throw new Error(incompleteRequests);
      before = page.next_sequence;
      snapshot = page.snapshot_sequence;
    }
  }
}

type RequestLoad = { threads: Thread[]; state: 'loading' | 'done' | 'partial' | 'failed'; retry: () => void };

function useRequests(role: string): RequestLoad {
  const [threads, setThreads] = useState<Thread[]>([]);
  const [state, setState] = useState<RequestLoad['state']>('loading');
  const [attempt, setAttempt] = useState(0);
  useEffect(() => {
    const controller = new AbortController();
    const submitter = role === 'submitter';
    const scopes = submitter ? ['', 'project'] : [''];
    let anyRows = false;
    setThreads([]);
    setState('loading');
    const add = (rows: Thread[]) => {
      if (rows.length) anyRows = true;
      setThreads((previous) => mergeThreads(previous, rows));
    };
    (async () => {
      try {
        for (const scope of scopes) await readRequests(submitter, scope, controller.signal, add);
        if (!controller.signal.aborted) setState('done');
      } catch {
        if (!controller.signal.aborted) setState(anyRows ? 'partial' : 'failed');
      }
    })();
    return () => controller.abort();
  }, [role, attempt]);
  return { threads, state, retry: () => setAttempt((value) => value + 1) };
}

type NotebookPages = { pages: PageInfo[]; truncated: boolean; failed: boolean };
type NotebookLoad = { list?: NotebookSummary[]; listFailed: boolean; pending: boolean; pages: Record<string, NotebookPages>; retry: () => void };

// useNotebooks reads the notebook list, then each notebook's pages, three at a time. A notebook whose pages cannot be read
// is marked failed and the rest still show.
function useNotebooks(): NotebookLoad {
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
      let next = 0;
      const readNext = async () => {
        while (next < notebooks.length && !signal.aborted) {
          const notebook = notebooks[next++];
          let state: NotebookPages;
          try {
            const value = await notebookLoad<PageList>(`/${encodeURIComponent(notebook.name)}/pages`, signal);
            state = { pages: value.pages ?? [], truncated: value.truncated, failed: false };
          } catch {
            if (signal.aborted) return;
            state = { pages: [], truncated: false, failed: true };
          }
          if (!signal.aborted) setPages((previous) => ({ ...previous, [notebook.name]: state }));
        }
      };
      await Promise.all(Array.from({ length: Math.min(notebookLoadsAtOnce, notebooks.length) }, readNext));
      if (!signal.aborted) setPending(false);
    })();
    return () => controller.abort();
  }, [attempt]);
  return { list, listFailed, pending, pages, retry: () => setAttempt((value) => value + 1) };
}

type SearchLoad = { results: PageResult[]; truncated: boolean; searching: boolean; failed: boolean; retry: () => void };

// usePageSearch asks for the pages whose text matches, the same search Ctrl+K makes. An answer for an older search is
// never shown for the current one.
function usePageSearch(term: string): SearchLoad {
  const tooLong = [...term].length > searchLimit;
  const [answer, setAnswer] = useState<{ q: string; results: PageResult[]; truncated: boolean }>();
  const [failedFor, setFailedFor] = useState('');
  const [attempt, setAttempt] = useState(0);
  useEffect(() => {
    if (!term || tooLong) return;
    const controller = new AbortController();
    const timer = window.setTimeout(() => {
      findPages<PageSearch>('/search?' + new URLSearchParams({ q: term }), controller.signal)
        .then((data) => {
          if (controller.signal.aborted) return;
          setAnswer({ q: term, results: data.results ?? [], truncated: data.truncated });
          setFailedFor('');
        })
        .catch(() => { if (!controller.signal.aborted) setFailedFor(term); });
    }, searchPauseMs);
    return () => { window.clearTimeout(timer); controller.abort(); };
  }, [term, tooLong, attempt]);
  const done = !!term && answer?.q === term;
  return {
    results: done ? answer.results : [],
    truncated: done && answer.truncated,
    searching: !!term && !tooLong && !done && failedFor !== term,
    failed: !!term && !tooLong && failedFor === term,
    retry: () => { setFailedFor(''); setAttempt((value) => value + 1); },
  };
}

type Row = {
  key: string; kind: RowKind; title: string; project: string; label: string; updated: number; href: string; rank: number;
  status?: Status; agent?: string; owner?: string; textMatch: boolean;
};

// buildRows turns each source into rows. A project is named by its notebook's title when the notebook list has it, and by
// its alias otherwise. Only what the person may see reaches here: the Worker and the request listings already apply that.
function buildRows(threads: Thread[], list: NotebookSummary[] | undefined, pages: Record<string, NotebookPages>, results: PageResult[]): Row[] {
  const titles = new Map((list ?? []).map((notebook) => [notebook.name, notebook.title || notebook.name]));
  for (const result of results) if (!titles.has(result.notebook)) titles.set(result.notebook, result.notebook_title || result.notebook);
  const labelOf = (project: string) => titles.get(project) ?? project;
  const textHits = new Set(results.map((result) => `page:${result.notebook}/${result.file}`));
  const rows: Row[] = [];
  for (const thread of threads) {
    const status = requestStatus(thread).key;
    const project = thread.project ?? '';
    rows.push({
      key: `request:${thread.id}`, kind: 'request', title: threadLabel(thread), project, label: labelOf(project),
      updated: Date.parse(thread.updated_at) || 0, href: `#request/${encodeURIComponent(thread.id)}`,
      rank: status === 'needs_you' ? 0 : status === 'review' ? 1 : 2, status: statusEntry(status),
      agent: thread.assigned_agent || undefined, owner: thread.owner ? thread.owner_name || thread.owner : undefined, textMatch: false,
    });
  }
  const newest = new Map<string, number>();
  for (const notebook of list ?? []) {
    const loaded = pages[notebook.name]?.pages ?? [];
    const latest = loaded.reduce((most, page) => Math.max(most, Date.parse(page.updated_at) || 0), 0);
    rows.push({
      key: `notebook:${notebook.name}`, kind: 'notebook', title: notebook.title || notebook.name, project: notebook.name, label: labelOf(notebook.name),
      updated: latest, href: notebookHref(notebook.name), rank: 2, textMatch: false,
    });
  }
  const keys = new Set<string>();
  for (const [name, state] of Object.entries(pages)) {
    for (const page of state.pages) {
      const key = `page:${name}/${page.file}`;
      const updated = Date.parse(page.updated_at) || 0;
      keys.add(key);
      newest.set(key, updated);
      rows.push({
        key, kind: 'page', title: page.title || page.file, project: name, label: labelOf(name), updated,
        href: pageHref(name, page.file), rank: 2, textMatch: textHits.has(key),
      });
    }
  }
  for (const result of results) {
    const key = `page:${result.notebook}/${result.file}`;
    if (keys.has(key)) continue;
    keys.add(key);
    rows.push({
      key, kind: 'page', title: result.title || result.file, project: result.notebook, label: labelOf(result.notebook),
      updated: newest.get(key) ?? 0, href: pageHref(result.notebook, result.file), rank: 2, textMatch: true,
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

// EverythingRow shows one mark: a request's status, or a notebook's or page's kind. A project that only repeats the
// row's title is left out, so a notebook does not name itself twice. A limited
// project shows its lock beside its name, which for a notebook is the title.
function EverythingRow({ row, gap }: { row: Row; gap: boolean }) {
  const kind = rowWords[row.kind];
  const project = row.label && row.label !== row.title ? row.label : '';
  const name = row.status ? `${kind}: ${row.status.word}` : kind;
  return <li className={`every-row${gap ? ' every-gap' : ''}`} data-kind={row.kind}>
    {row.status
      ? <span className="every-mark" role="img" aria-label={name} title={name} data-tone={row.status.tone}><Icon name={statusIcons[row.status.key]} /></span>
      : <span className="every-mark" role="img" aria-label={name} title={name}><Icon name={rowIcons[row.kind]} /></span>}
    <span className="every-title"><a className="every-link" href={row.href}>{row.title}</a>{!project && <ProjectLock name={row.project} />}</span>
    {project && <span className="every-project"><span className="every-project-name">{project}</span><ProjectLock name={row.project} /></span>}
    <span className="every-face">{row.agent ? <Face name={row.agent} agent /> : row.owner ? <Face name={row.owner} /> : null}</span>
    {row.updated > 0 && <time className="every-time" dateTime={new Date(row.updated).toISOString()} title={new Date(row.updated).toLocaleString()}>{shortAge(row.updated)}</time>}
  </li>;
}

// EveryError is a list error with the warning mark, placed under the filters so it never moves them.
function EveryError({ message, retry }: { message: string; retry: () => void }) {
  return <p data-message="error" className="list-error every-error"><Icon name="warning" /><span>{message}</span>
    <button type="button" className="secondary" onClick={retry}>Try again</button></p>;
}

export function EverythingPage({ role, hash, onNewRequest }: { role: string; hash: string; onNewRequest: () => void }) {
  const address = useMemo(() => readAddress(hash), [hash]);
  const term = address.q.trim();
  const requests = useRequests(role);
  const notebooks = useNotebooks();
  const search = usePageSearch(term);
  const tooLong = [...term].length > searchLimit;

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

  const rows = useMemo(() => buildRows(requests.threads, notebooks.list, notebooks.pages, search.results), [requests.threads, notebooks.list, notebooks.pages, search.results]);
  // The project menu offers the projects of every row the person can see, before any filter narrows them. A project in
  // the address that is not in that list still shows as the filter, under the raw value, so the menu never reads All.
  const projects = useMemo(() => {
    const labels = new Map<string, string>();
    for (const row of rows) if (row.project) labels.set(row.project, row.label);
    const sorted = [...labels].sort((a, b) => a[1].localeCompare(b[1]));
    if (address.project && !labels.has(address.project)) sorted.unshift([address.project, address.project]);
    return sorted;
  }, [rows, address.project]);
  const matching = useMemo(() => {
    const needle = term.toLocaleLowerCase();
    return rows
      .filter((row) => (address.kind === 'all' || row.kind === address.kind)
        && (!address.project || row.project === address.project)
        && (!needle || row.textMatch || row.title.toLocaleLowerCase().includes(needle)))
      .sort((a, b) => a.rank - b.rank || b.updated - a.updated || a.title.localeCompare(b.title));
  }, [rows, term, address.kind, address.project]);
  const waiting = requests.state === 'loading' || notebooks.pending || search.searching;
  const viewKey = JSON.stringify([term, address.kind, address.project]);
  const [focusInside, setFocusInside] = useState(false);
  const [hoverInside, setHoverInside] = useState(false);
  const listRef = useRef<HTMLUListElement>(null);
  // The full order waits while rows arrive, while focus is in the list and while the pointer is over it.
  const visible = useRowOrder(viewKey, matching, waiting || focusInside || hoverInside);

  const [limit, setLimit] = useState(pageSize);
  useEffect(() => { setLimit(pageSize); }, [term, address.kind, address.project]);
  const shown = visible.slice(0, limit);
  const hasRows = shown.length > 0;
  // A list that empties or leaves the page takes its pointer and focus with it, so neither holds the order afterwards.
  useEffect(() => {
    if (!hasRows) { setFocusInside(false); setHoverInside(false); }
    else if (!listRef.current?.contains(document.activeElement)) setFocusInside(false);
  }, [hasRows, shown.length]);

  const failedNotebooks = Object.entries(notebooks.pages).filter(([, state]) => state.failed).map(([name]) => titleOf(notebooks.list, name));
  const truncatedNotebooks = Object.entries(notebooks.pages).filter(([, state]) => state.truncated).map(([name]) => titleOf(notebooks.list, name));
  const incomplete = requests.state === 'partial' || requests.state === 'failed' || notebooks.listFailed || failedNotebooks.length > 0 || search.failed || search.truncated || waiting;
  // A search or a project narrows the list to what it names; a kind alone does not, so an empty kind says nothing yet.
  const narrowed = !!term || !!address.project;
  const emptyWords = narrowed ? (incomplete ? 'Nothing found in what loaded.' : 'Nothing found.') : (incomplete ? 'Nothing yet in what loaded.' : 'Nothing yet.');
  const showEmpty = shown.length === 0 && !waiting;
  function clearAll() { openAddress({ q: '', project: '', kind: 'all' }); }
  const emptyAction = narrowed
    ? <button type="button" className="secondary" onClick={clearAll}>Clear</button>
    : address.kind === 'notebook'
      ? <button type="button" className="secondary" onClick={() => { window.location.hash = '#notebooks/new'; }}>New notebook</button>
      : <button type="button" className="secondary" onClick={onNewRequest}>New request</button>;
  useAnnounce(requests.state === 'failed' && requestsFailure, 'assertive');
  useAnnounce(showEmpty && emptyWords);

  return <Page id="everything" className="everything-page" title="Everything">
    <div className="every-tools">
      <form role="search" className="every-search" onSubmit={submitSearch}>
        <Icon name="search" />
        <input type="search" aria-label="Search" placeholder="Search" autoComplete="off" value={draft} onChange={(event) => setDraft(event.target.value)} />
      </form>
      <div className={`every-kinds${address.kind !== 'all' ? ' filtered' : ''}`} role="group" aria-label="Kind">
        {kinds.map((kind) => <button key={kind} type="button" aria-pressed={address.kind === kind}
          onClick={() => openAddress({ ...address, kind })}>{kindWords[kind]}</button>)}
      </div>
      <div className={`every-project-field${address.project ? ' filtered' : ''}`}>
        <Select listboxLabel="Project" triggerLabel="Project" value={address.project} onChange={(event) => openAddress({ ...address, project: event.target.value })}>
          <option value="">All projects</option>
          {projects.map(([alias, label]) => <option key={alias} value={alias}>{label}</option>)}
        </Select>
      </div>
    </div>
    <div className="every-notes">
      {requests.state === 'failed' && <EveryError message={requestsFailure} retry={requests.retry} />}
      {requests.state === 'partial' && <EveryError message="Some requests could not be loaded. This list is not complete." retry={requests.retry} />}
      {notebooks.listFailed && <EveryError message="Notebooks could not be read." retry={notebooks.retry} />}
      {!notebooks.listFailed && failedNotebooks.length > 0 && <EveryError message={`Pages of ${failedNotebooks.join(', ')} could not be read.`} retry={notebooks.retry} />}
      {search.failed && <EveryError message="Page text could not be searched." retry={search.retry} />}
      {truncatedNotebooks.length > 0 && <p className="muted" data-message="note">{`More pages than are listed: ${truncatedNotebooks.join(', ')}.`}</p>}
      {tooLong && <p className="muted" data-message="note">Use up to 200 characters to search pages.</p>}
      {search.searching && <p className="muted" data-message="note">Searching page text…</p>}
      {search.truncated && <p className="muted" data-message="note">More pages may match. Try a longer search.</p>}
      {requests.state === 'loading' && <p className="muted" data-message="note">Loading requests…</p>}
      {notebooks.pending && !notebooks.listFailed && <p className="muted" data-message="note">Loading notebooks…</p>}
    </div>
    {hasRows && <ul ref={listRef} className="every-list" aria-label="Everything" onFocus={() => setFocusInside(true)}
      onPointerEnter={() => setHoverInside(true)} onPointerLeave={() => setHoverInside(false)}
      onBlur={(event) => { if (!event.currentTarget.contains(event.relatedTarget as Node | null)) setFocusInside(false); }}>
      {shown.map((row, index) => <EverythingRow key={row.key} row={row} gap={index > 0 && shown[index - 1].rank < 2 && row.rank === 2} />)}
    </ul>}
    {shown.length === 0 && waiting && <LoadingRows />}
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

import { Select } from './select';
import { Icon, IconButton, IconLink } from './icons';
import { Face } from './face';
import { date, shortAgo } from './dates';
import { ProjectLock } from './project-lock';
import { useFolderLabel } from './folder-names';
import { previewLoad } from './project-preview';
import { useCallback, useEffect, useRef, useState } from 'react';
import type { FormEvent, ReactNode } from 'react';
import { jobStatus, statusEntry, StatusChip } from './status';
import { useAnnounce, useAnnounceChange } from './announcer';
import { openCommandMenu } from './app-shell';
import { ListError, LoadingRows, Page } from './page';
import { decodePart, downloadFailure, messageOf, notebookCall, NotebookError, notebookZip, saveFile, type NotebookSummary, type PageList, type WorkingHandOff } from './notebook-api';
import { notebookHref, notebookResultHref, pageHref } from './notebook-links';
import { pageFileName } from './page-names';
import { BookContents } from './book-contents';
import { PageTypeButton, PageTypeFilter, PageTypeMark } from './page-type-mark';
import { typeHead, typeOf, type PageType } from './page-types';
import { handService, type HandSetup } from './notebook-hand';
import { NotebookPage, PageBoundary } from './notebook-page';
import { OldVersion, PageHistory } from './notebook-history';
import { ResultScreen } from './notebook-review';

// The notebook screens' shell: the list of notebooks, a notebook's pages, and the choice of notebook screen for the
// address. A page, its History, hand-offs and reviews live in the notebook-*.tsx modules beside this one.

// notebookPrivacyWords says where a notebook's text goes. It holds on every setup: pages are files in the projects
// folder, and a hand-off sends the request and the notebook text to the AI service the operator chose, which everyone can see in Agents.
const notebookPrivacyWords = (service?: string) => `Pages are plain files on your Factory server. Work you give an agent, and the notebook text, go to ${service || 'the AI service on the Agents page'}.`;

export const notebookTemplates = [
  { id: 'blank', label: 'Blank' },
  { id: 'house-renovation', label: 'House renovation' },
  { id: 'property-purchase', label: 'Property purchase' },
  { id: 'product-research', label: 'Product research' },
  { id: 'compare-options', label: 'Compare options' },
  { id: 'diary', label: 'Diary' },
];

const loadFailure = "Factory couldn't load the pages.";
const listFailure = "Factory couldn't load your notebooks.";

// notebookRoute reads #notebook/<name>, #notebook/<name>/<page file>, the page's History at
// .../history, one old version at .../history/<version>, and an agent's result at
// #notebook/<name>/result/<job id>. A page file always ends in .md, so "result" is never a page.
export function notebookRoute(hash: string): { name: string; file: string; history: boolean; version: string; result: string } {
  const [name = '', file = '', section = '', version = ''] = hash.replace(/^#notebook\//, '').split('/').map(decodePart);
  if (file === 'result') return { name, file: '', history: false, version: '', result: section };
  return { name, file, history: section === 'history', version, result: '' };
}

// AgentOf names the agent on a request the app has already loaded.
type AgentOf = (threadID: string) => string | undefined;

// NotebookScreen chooses the notebook screen for the address.
export function NotebookScreen({ csrf, hash, setup, agentOf }: { csrf: string; hash: string; setup: HandSetup; agentOf: AgentOf }) {
  const { name, file, history, version, result } = notebookRoute(hash);
  if (name && result) {
    return <PageBoundary key={hash}><ResultScreen key={`${name}/${result}`} csrf={csrf} name={name} jobID={result} /></PageBoundary>;
  }
  return (
    <PageBoundary key={hash}>
      {!name && <NotebooksPage csrf={csrf} agentOf={agentOf} />}
      {name && file && history && version && <OldVersion key={`${name}/${file}/${version}`} csrf={csrf} name={name} file={file} version={version} />}
      {name && file && history && !version && <PageHistory key={`${name}/${file}/history`} name={name} file={file} />}
      {name && file && !history && <NotebookPage key={`${name}/${file}`} csrf={csrf} name={name} file={file} setup={setup} />}
      {name && !file && <NotebookPages key={name} csrf={csrf} name={name} serviceLabel={handService(setup.agents)} />}
    </PageBoundary>
  );
}

// workingRefreshMs is how often the Working on list reloads while the page is open.
const workingRefreshMs = 5000;

// WorkingCounts summarizes every hand-off the Working on list reads. Partial means the counts may miss some.
type WorkingCounts = { total: number; running: number; ready_to_review: number; finished: number; failed: number; partial: boolean };

// workingSummaryLine words the counts for screen readers, which hear them when they change; the rows show the same on
// screen. It leaves out the failed part, and is empty when there is one hand-off or none.
function workingSummaryLine(counts: WorkingCounts): string {
  if (counts.total <= 1) return '';
  const total = `${counts.partial ? 'at least ' : ''}${counts.total}`;
  if (counts.finished === counts.total) return `${counts.partial ? 'At least ' : 'All '}${counts.total} hand-offs finished`;
  const parts: string[] = [];
  if (counts.running > 0) parts.push(`${counts.running} of ${total} hand-offs ${counts.running === 1 ? 'is' : 'are'} still running`);
  else if (counts.finished === 0 && counts.ready_to_review > 0) {
    parts.push(`${counts.ready_to_review} of ${total} hand-offs ${counts.ready_to_review === 1 ? 'is' : 'are'} ready to review`);
    return parts.join('; ');
  } else parts.push(`${counts.finished} of ${total} hand-offs finished`);
  if (counts.ready_to_review > 0) parts.push(`${counts.ready_to_review} ${counts.ready_to_review === 1 ? 'is' : 'are'} ready to review`);
  return parts.join('; ');
}

function ShelfBook({ notebook }: { notebook: NotebookSummary }) {
  const { name, title } = notebook;
  const label = title || name;
  const project = useFolderLabel()(name).project;
  const target = useRef<HTMLLIElement>(null);
  const [info, setInfo] = useState<{ count: string; latest?: string; contents: PageList['pages'] }>();
  // The directory only supplies the name and title. Share the canvas queue for visible books.
  useEffect(() => {
    const controller = new AbortController();
    const observer = new IntersectionObserver(entries => {
      if (!entries.some(entry => entry.isIntersecting)) return;
      observer.disconnect();
      previewLoad<PageList>('/' + encodeURIComponent(name) + '/pages', controller.signal).then(({ pages: listed, truncated }) => {
        const pages = listed ?? [];
        const latest = pages.reduce((last, page) => Math.max(last, Date.parse(page.updated_at) || 0), 0);
        setInfo({ contents: pages.slice(0, 3), count: String(pages.length) + (truncated ? '+' : ''), latest: latest ? new Date(latest).toISOString() : undefined });
      }).catch(() => { /* The notebook still opens without a preview. */ });
    });
    observer.observe(target.current!);
    return () => { observer.disconnect(); controller.abort(); };
  }, [name]);
  return <li ref={target} className="shelf-book">
    <a className="notebook-link" href={notebookHref(name)}>
      <span className="notebook-cover" aria-hidden="true">{Array.from(label.trim())[0]?.toUpperCase()}</span>
      <span className="shelf-title">{label}</span><ProjectLock name={name}/>
    </a>
    {info && <BookContents pages={info.contents}/>}
    <div className="shelf-meta">
      {project && <span className="shelf-project" title={project.name}>{project.name}</span>}
      {info && <span className="shelf-count"><Icon name="page"/>{info.count}<span className="sr-only">{info.count === '1' ? ' page' : ' pages'}</span></span>}
      {info?.latest && <time dateTime={info.latest} title={date(info.latest)}>{shortAgo(info.latest)}</time>}
    </div>
  </li>;
}

// NotebooksPage lists the notebooks and offers New notebook.
// projects changes when the projects the person may open do, so the list is read again.
export function NotebooksPage({ csrf, agentOf, projects }: { csrf: string; agentOf: AgentOf; projects?: string }) {
  const [notebooks, setNotebooks] = useState<NotebookSummary[]>();
  const [failed, setFailed] = useState('');
  // The Board links to #notebooks/new to open the New notebook form straight away.
  const [creating, setCreating] = useState(() => window.location.hash === '#notebooks/new');
  const [attempt, setAttempt] = useState(0);
  const [pending, setPending] = useState(false);
  const [working, setWorking] = useState<WorkingHandOff[]>();
  const [workingMore, setWorkingMore] = useState(false);
  const [workingCounts, setWorkingCounts] = useState<WorkingCounts>();
  const [workingFailed, setWorkingFailed] = useState(false);
  // At most one read is in flight, so a slow read is not joined by the next tick or by Try again.
  const workingBusy = useRef(false);
  const workingMounted = useRef(false);
  // A failed refresh keeps the last list on screen next to the alert, so a hand-off is not shown as gone by a blip.
  const loadWorking = useCallback(() => {
    if (workingBusy.current) return;
    workingBusy.current = true;
    notebookCall<{ hand_offs: WorkingHandOff[]; more: boolean; counts?: WorkingCounts }>('/working')
      .then((value) => {
        if (!workingMounted.current) return;
        setWorking(value.hand_offs);
        setWorkingMore(value.more);
        setWorkingCounts(value.counts);
        setWorkingFailed(false);
      })
      .catch(() => { if (workingMounted.current) setWorkingFailed(true); })
      .finally(() => { workingBusy.current = false; });
  }, []);
  useEffect(() => {
    workingMounted.current = true;
    loadWorking();
    // The list refreshes while the page is open, so a finished hand-off leaves it and a new one appears without a reload.
    const timer = window.setInterval(() => { if (!document.hidden) loadWorking(); }, workingRefreshMs);
    return () => {
      workingMounted.current = false;
      window.clearInterval(timer);
    };
  }, [loadWorking]);
  useEffect(() => {
    let active = true;
    setPending(true);
    notebookCall<{ notebooks: NotebookSummary[] }>('')
      .then((value) => { if (active) { setNotebooks(value.notebooks); setFailed(''); } })
      .catch((caught) => { if (active) setFailed(caught instanceof NotebookError && caught.message ? caught.message : listFailure); })
      .finally(() => { if (active) setPending(false); });
    return () => { active = false; };
  }, [attempt, projects]);
  const workingSummary = workingCounts ? workingSummaryLine(workingCounts) : '';
  // Working on is left out while it loads and when it has nothing to show, so an empty list adds no weight to the page.
  const failures = workingSummary && workingCounts ? workingCounts.failed : 0;
  const showWorking = workingFailed || (working?.length ?? 0) > 0 || failures > 0;
  useAnnounce(failed, 'assertive');
  useAnnounce(!failed && !notebooks && 'Loading notebooks', 'polite', 1000);
  useAnnounceChange(workingSummary);
  useAnnounce(workingFailed && 'Could not load what is being worked on.', 'assertive');
  return (
    <Page id="notebooks" className="notebook-page" title="Notebooks" back={<IconLink icon="back" label="Back to assets" href="#everything" />}
      tools={<>
        <IconButton icon="search" label="Search pages" onClick={openCommandMenu} />
        {!creating && <button type="button" onClick={() => setCreating(true)}>New notebook</button>}
      </>}
      messages={<>
        {failed && <ListError message={failed} pending={pending} retry={() => setAttempt((value) => value + 1)} />}
        {!failed && !notebooks && <LoadingRows />}
      </>}>
      {creating && <NewNotebook csrf={csrf} cancel={() => setCreating(false)} />}
      {notebooks && notebooks.length === 0 && <p className="empty">No notebooks yet.</p>}
      {notebooks && notebooks.length > 0 && (
        <ul className="notebook-list" aria-label="Your notebooks">
          {notebooks.map(notebook => <ShelfBook key={notebook.name} notebook={notebook}/>)}
        </ul>
      )}
      {showWorking && <section className="working-on" aria-labelledby="working-on-title">
        <div className="working-head">
          <h2 id="working-on-title">Working on{!!working?.length && <> <span className="count-badge">{working.length}{workingMore ? '+' : ''}</span></>}</h2>
          {failures > 0 && <a className="working-failed" href="#threads-title" title="See failed requests">{failures} failed or stopped</a>}
        </div>
        {workingFailed && <ListError message="Could not load what is being worked on." retry={loadWorking} />}
        {working && working.length > 0 && (
          <ul className="working-list" aria-label="Working on">
            {working.map((item) => {
              const title = notebooks?.find((notebook) => notebook.name === item.notebook)?.title || item.notebook;
              // A queued hand-off has no helper yet; Factory does not record a wait beyond that, so the reason says only that.
              const status = item.changes_waiting ? statusEntry('review') : jobStatus(item);
              const agent = agentOf(item.thread_id);
              const href = item.changes_waiting ? notebookResultHref(item.notebook, item.job_id) : notebookHref(item.notebook);
              return (
                <li key={item.job_id}>
                  <span className="row-mark" data-tone={status.tone} aria-hidden="true"><Icon name={status.icon}/></span>
                  <a className="working-link" href={href}>{item.request || title}</a>
                  {item.request && <span className="working-notebook">{title}</span>}
                  {agent && <Face name={agent} agent/>}
                  <StatusChip status={status}/>
                </li>
              );
            })}
          </ul>
        )}
      </section>}
    </Page>
  );
}

// NewNotebook takes a title and a starting template. Success opens the new notebook.
function NewNotebook({ csrf, cancel }: { csrf: string; cancel: () => void }) {
  const [title, setTitle] = useState('');
  const [template, setTemplate] = useState('blank');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  async function submit(event: FormEvent) {
    event.preventDefault();
    setBusy(true);
    setError('');
    try {
      const created = await notebookCall<{ name: string }>('', 'POST', csrf, { title: title.trim(), template });
      window.location.hash = notebookHref(created.name);
    } catch (caught) {
      setError(messageOf(caught));
      setBusy(false);
    }
  }
  const needsTitle = title.trim() === '';
  const hint = needsTitle ? 'new-notebook-hint' : undefined;
  useAnnounce(error, 'assertive');
  return (
    <section className="new-notebook">
    <form className="notebook-form" onSubmit={submit} aria-labelledby="new-notebook-title">
      <h2 id="new-notebook-title">New notebook</h2>
      <label htmlFor="notebook-title">Notebook title</label>
      <input id="notebook-title" value={title} maxLength={80} required aria-describedby={hint} onChange={(event) => setTitle(event.target.value)} />
      <label htmlFor="notebook-template">Start from</label>
      <Select listboxLabel="Start from" id="notebook-template" value={template} onChange={(event) => setTemplate(event.target.value)}>
        {notebookTemplates.map((option) => <option key={option.id} value={option.id}>{option.label}</option>)}
      </Select>
      {error && <p data-message="error" className="notebook-error">{error}</p>}
      <div className="actions">
        <button type="submit" disabled={busy || needsTitle} aria-describedby={hint}>{busy ? 'Creating…' : 'Create notebook'}</button>
        <button type="button" className="secondary" onClick={cancel}>Cancel</button>
      </div>
      {needsTitle && <p id="new-notebook-hint" className="muted">Add a title first.</p>}
    </form>
    </section>
  );
}

// maxPageNames is how many names a new page tries when pages with its title are already there.
const maxPageNames = 20;

// NewPage takes a title, which is also the name of the page's file. Success opens the new page. An empty notebook
// always shows it, so it has no cancel there. startType is the type the list is narrowed to.
export function NewPage({ csrf, name, startType = 'note', cancel, project }: {
  csrf: string; name: string | undefined; startType?: PageType; cancel?: () => void; project?: (busy: boolean) => ReactNode;
}) {
  const [title, setTitle] = useState('');
  const [type, setType] = useState(startType);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const words = title.trim();
  async function submit(event: FormEvent) {
    event.preventDefault();
    if (busy || !words || !name) return;
    setBusy(true);
    setError('');
    for (let attempt = 1; ; attempt++) {
      const file = pageFileName(words, attempt);
      try {
        // A save without a base hash never replaces a page.
        await notebookCall(`/${encodeURIComponent(name)}/pages/${encodeURIComponent(file)}`, 'PUT', csrf, { content: `${typeHead(type)}# ${words}\n\n`, base_hash: '' });
        window.location.hash = pageHref(name, file);
        return;
      } catch (caught) {
        if (caught instanceof NotebookError && caught.code === 'page_exists' && attempt < maxPageNames) continue;
        setError(messageOf(caught));
        setBusy(false);
        return;
      }
    }
  }
  useAnnounce(error, 'assertive');
  return (
    <form className="new-page" onSubmit={submit} aria-label="New page"
      onKeyDown={(event) => { if (event.key === 'Escape' && !event.nativeEvent.isComposing && !busy) cancel?.(); }}>
      {project?.(busy)}
      <PageTypeButton type={type} disabled={busy} onPick={setType} />
      <input aria-label="Page title" placeholder="Page title" value={title} maxLength={120} required autoComplete="off" autoFocus={Boolean(cancel)}
        aria-invalid={error ? true : undefined} aria-describedby={error ? 'new-page-error' : undefined} onChange={(event) => setTitle(event.target.value)} />
      <button type="submit" disabled={busy || !words || !name}>{busy ? 'Creating…' : 'Create'}</button>
      {cancel && <IconButton icon="close" label="Cancel" disabled={busy} onClick={cancel} />}
      {error && <p id="new-page-error" data-message="error" className="notebook-error">{error}</p>}
    </form>
  );
}

// NotebookPages lists one notebook's pages. Files Factory cannot show are listed as skipped, with the reason.
function NotebookPages({ csrf, name, serviceLabel }: { csrf: string; name: string; serviceLabel?: string }) {
  const [title, setTitle] = useState('');
  const [list, setList] = useState<PageList>();
  const [attempt, setAttempt] = useState(0);
  const [failed, setFailed] = useState('');
  const [downloading, setDownloading] = useState(false);
  // creating is false once the form was closed, and then its button has the focus again.
  const [creating, setCreating] = useState<boolean>();
  const [actionError, setActionError] = useState('');
  const [type, setType] = useState<PageType | null>(null);
  useEffect(() => {
    let active = true;
    Promise.all([
      notebookCall<{ notebooks: NotebookSummary[] }>(''),
      notebookCall<PageList>(`/${encodeURIComponent(name)}/pages`),
    ])
      .then(([notebooks, pages]) => {
        if (!active) return;
        setTitle(notebooks.notebooks.find((notebook) => notebook.name === name)?.title || name);
        setList(pages);
      })
      .catch((caught) => { if (active) setFailed(caught instanceof NotebookError && caught.message ? caught.message : loadFailure); });
    return () => { active = false; };
  }, [name, attempt]);
  const downloadNotebook = async () => {
    setDownloading(true);
    setActionError('');
    try {
      saveFile(await notebookZip(name), `${name}.zip`);
    } catch (caught) {
      setActionError(caught instanceof NotebookError && caught.message ? caught.message : downloadFailure);
    } finally {
      setDownloading(false);
    }
  };
  const shown = (list?.pages ?? []).filter((page) => !type || typeOf(page.type).value === type)
    .sort((a, b) => (Date.parse(b.updated_at) || 0) - (Date.parse(a.updated_at) || 0));
  useAnnounce(failed, 'assertive');
  useAnnounce(!failed && !list && 'Loading pages', 'polite', 1000);
  useAnnounce(actionError, 'assertive');
  return (
    <Page id="notebook" className="notebook-page" title={title}
      back={<IconLink icon="back" label="Back to notebooks" href="#notebooks" />}
      tools={<>
        {list && list.pages.length > 0 && !creating && <IconButton icon="plus" label="New page" autoFocus={creating === false} onClick={() => setCreating(true)} />}
        <IconLink icon="info" label={notebookPrivacyWords(serviceLabel)} href="#agents" />
        {list && list.pages.length > 0 && <IconButton icon="download" label={downloading ? 'Preparing the zip…' : 'Download the whole notebook (.zip)'} disabled={downloading} onClick={() => void downloadNotebook()} />}
      </>}
      messages={<>
        {failed && <ListError message={failed} retry={() => { setFailed(''); setAttempt(value => value + 1); }} />}
        {!failed && !list && <LoadingRows />}
        {actionError && <p data-message="error" className="notebook-error">{actionError}</p>}
      </>}>
      {list && list.pages.length === 0 && <NewPage csrf={csrf} name={name} />}
      {list && list.pages.length > 0 && creating && <NewPage csrf={csrf} name={name} startType={type ?? undefined} cancel={() => setCreating(false)} />}
      {list && <PageTypeFilter types={list.pages.map((page) => page.type)} value={type} onPick={setType} />}
      {list && list.pages.length > 0 && (
        <ul className="page-list" aria-label="Pages">
          {shown.map((page) => (
            <li key={page.file}>
              <PageTypeMark type={page.type} />
              <a className="page-link" href={pageHref(name, page.file)}>{page.title || page.file}</a>
              <time dateTime={page.updated_at} title={date(page.updated_at)}>{shortAgo(page.updated_at)}</time>
            </li>
          ))}
        </ul>
      )}
      {list?.truncated && <p className="muted">This notebook has more pages than are listed here.</p>}
      {list && list.skipped.length > 0 && (
        <>
          <h2>Not shown</h2>
          <ul className="skipped-list" aria-label="Skipped files">
            {list.skipped.map((entry) => (
              <li key={entry.file}>
                <span className="row-mark" data-tone="warn" aria-hidden="true"><Icon name="warning" /></span>
                <span><strong>{entry.file}</strong>: {entry.problem}</span>
              </li>
            ))}
          </ul>
        </>
      )}
    </Page>
  );
}

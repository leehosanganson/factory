import { useEffect, useMemo, useRef, useState } from 'react';
import { LiveError, livePath, openLive, openStream, retryDelay, type LiveStream } from './live/transport';
import { IconButton, IconLink } from './icons';
import { Markdown } from './markdown';
import { pageBody } from './page-types';
import { LoadedPageLinks } from './page-links';
import { useAnnounce } from './announcer';
import { PageChange, SameBlock } from './page-change-view';
import { isParagraph, pageChanges, type Change } from './page-changes';
import { ListError, Page, QuietEmpty } from './page';
import { messageOf, notebookCall, NotebookError, type PageRead, type VersionList, type Version, type VersionRead } from './notebook-api';
import { historyHref, pageHref, versionHref } from './notebook-links';
import { carryNotice, PageBoundary } from './notebook-page';
import { Makers } from './maker-faces';
import { makerWords } from './version-makers';

// A page's History: the list of its saved versions, and one version, read-only. An old version can be restored.

const staleRestoreMessage = 'This page changed since you opened its History. Reload the History to see the newest versions, then restore again.';
// Why a version shows whole, with no changes marked.
const notListed = "This is the whole version. The one before it is no longer listed, so Factory can't show what changed.";
const notRead = "This is the whole version. Factory could not read the one before it, so it can't show what changed.";
const tooLong = 'This page is too long to show its changes. This is the whole version.';
const sameText = 'Both versions have the same text.';
const restoredNotice = 'Restored. The page shows the earlier version now, and the newer text is still in its History.';

// whenText shows a version time to the minute, such as "Dec 10, 9:00 AM", with the year when it is not this year.
function whenText(value: string): string {
  const time = new Date(value);
  if (Number.isNaN(time.getTime())) return '';
  const year = time.getFullYear() === new Date().getFullYear() ? undefined : 'numeric';
  return time.toLocaleString(undefined, { year, month: 'short', day: 'numeric', hour: 'numeric', minute: '2-digit' });
}

const clockText = (value: string) => new Date(value).toLocaleTimeString(undefined, { hour: 'numeric', minute: '2-digit' });

// dayText names the day of a version: Today, Yesterday, or its date.
function dayText(value: string): string {
  const time = new Date(value), now = new Date();
  if (Number.isNaN(time.getTime())) return '';
  const day = (days: number) => new Date(now.getFullYear(), now.getMonth(), now.getDate() - days).toDateString();
  if (time.toDateString() === day(0)) return 'Today';
  if (time.toDateString() === day(1)) return 'Yesterday';
  const year = time.getFullYear() === now.getFullYear() ? undefined : 'numeric';
  return time.toLocaleDateString(undefined, { year, month: 'short', day: 'numeric' });
}

// changeTitle is a version's title when it says more than who edited this page, which the row and the page name already show.
function changeTitle({ description, who, makers = [] }: Version, title: string): string {
  if (!description || description === 'Saved version') return '';
  const text = description.toLowerCase(), plain = 'edited ' + title.toLowerCase();
  const names = ['', 'you', who, ...makers.flatMap(({ name, agent }) => [name, agent ?? ''])];
  return title && names.some((name) => text === `${name} ${plain}`.toLowerCase().trim()) ? '' : description;
}

// pageTitles keeps the titles these screens have read, so the next one can show a page's title while it loads or when it fails.
const pageTitles = new Map<string, string>();

// readPage reads the page these screens are about, and passes it on as soon as it arrives.
async function readPage(pagePath: string, show: (page: PageRead) => void) {
  const loaded = await notebookCall<PageRead>(pagePath);
  pageTitles.set(pagePath, loaded.page.title);
  show(loaded);
}

// The editor closes when History opens. Listen for saves without joining as an editor or sending presence.
function useHistoryUpdates(name: string, file: string) {
  const [revision, setRevision] = useState(0);
  useEffect(() => {
    const path = livePath(name, file);
    let active = true, attempt = 0;
    let stream: LiveStream | undefined, timer: number | undefined;
    const refresh = () => setRevision(value => value + 1);
    function reconnect() {
      stream?.close();
      if (active) timer = window.setTimeout(connect, retryDelay(attempt++));
    }
    function connect() {
      void openLive(path).then(snapshot => {
        if (!snapshot || !active) return;
        stream = openStream(path, { client_id: snapshot.you.client_id, epoch: snapshot.epoch, from_seq: snapshot.seq }, {
          onOpen() { attempt = 0; refresh(); },
          onEvent({ event }) {
            if (event === 'saved') refresh();
            if (event === 'resync' || event === 'error') reconnect();
          },
          onLost(closed) { if (closed) reconnect(); },
        });
      }).catch(error => {
        if (error instanceof LiveError && [401, 403].includes(error.status)) return;
        reconnect();
      });
    }
    connect();
    window.addEventListener('focus', refresh);
    return () => {
      active = false;
      window.removeEventListener('focus', refresh);
      window.clearTimeout(timer);
      stream?.close();
    };
  }, [name, file]);
  return [revision, () => setRevision(value => value + 1)] as const;
}

// Count nonblank source lines, matching repeated lines once each. Moving a line isn't adding and removing it.
function lineCounts(before: string, after: string) {
  const lines = new Map<string, number>();
  for (const [text, sign] of [[before, -1], [after, 1]] as const) {
    for (const line of text.split(/\r?\n/)) if (line.trim()) lines.set(line, (lines.get(line) ?? 0) + sign);
  }
  let added = 0, removed = 0;
  for (const count of lines.values()) {
    if (count > 0) added += count;
    else removed -= count;
  }
  return { added, removed };
}

type Counts = ReturnType<typeof lineCounts>;

// The list has no sizes. Read visible pairs one version at a time, sharing the intervening text.
function useLineCounts(pagePath: string, history?: VersionList) {
  const list = useRef<HTMLOListElement>(null);
  const [sizes, setSizes] = useState<Record<string, Counts>>({});
  const measured = useRef(new Set<string>());
  useEffect(() => {
    if (!list.current || !history) return;
    const { versions, truncated } = history;
    const known = measured.current;
    const ids = new Set(versions.map(version => version.id));
    for (const id of known) if (!ids.has(id)) known.delete(id);
    const controller = new AbortController();
    const { signal } = controller;
    const visible = new Set<number>();
    const texts = new Map<string, string | undefined>();
    async function read(id: string) {
      if (!texts.has(id)) {
        const path = pagePath + '/history/' + encodeURIComponent(id);
        const result = await notebookCall<VersionRead>(path, 'GET', '', undefined, undefined, signal).catch(() => undefined);
        texts.set(id, result?.content);
      }
      return texts.get(id);
    }
    let busy = false;
    async function measure() {
      if (busy) return;
      busy = true;
      for (const index of visible) {
        if (signal.aborted) return;
        visible.delete(index);
        const { id } = versions[index], previous = versions[index + 1];
        if (known.has(id) || (!previous && truncated)) continue;
        const after = await read(id);
        if (after === undefined || signal.aborted) continue;
        const before = previous ? await read(previous.id) : '';
        if (before === undefined || signal.aborted) continue;
        const counts = lineCounts(before, after);
        known.add(id);
        setSizes(old => ({ ...old, [id]: counts }));
      }
      busy = false;
    }
    const observer = new IntersectionObserver(entries => {
      for (const entry of entries) {
        const index = Number((entry.target as HTMLElement).dataset.index);
        if (entry.isIntersecting) visible.add(index);
        else visible.delete(index);
      }
      void measure();
    });
    // A quick jump straight to a version needs no background reads.
    const rows = Array.from(list.current.children);
    const timer = window.setTimeout(() => rows.forEach(row => observer.observe(row)), 350);
    return () => { window.clearTimeout(timer); observer.disconnect(); controller.abort(); };
  }, [history, pagePath]);
  return { list, sizes };
}

function Size({ counts }: { counts?: Counts }) {
  if (!counts) return null;
  const { added, removed } = counts;
  const label = `Nonblank lines: ${added} added, ${removed} removed`;
  return <span className="history-size" role="img" aria-label={label} title={label}>
    {added > 0 && <span className="history-added">+{added}</span>}
    {removed > 0 && <span>−{removed}</span>}
    {!added && !removed && '='}
  </span>;
}

// PageHistory lists the saved versions of one page, newest first. Each version opens read-only.
export function PageHistory({ name, file }: { name: string; file: string }) {
  const [page, setPage] = useState<PageRead>();
  const [history, setHistory] = useState<VersionList>();
  const [revision, refresh] = useHistoryUpdates(name, file);
  const [failed, setFailed] = useState('');
  const pagePath = `/${encodeURIComponent(name)}/pages/${encodeURIComponent(file)}`;
  useEffect(() => {
    let active = true;
    Promise.all([readPage(pagePath, (loaded) => { if (active) setPage(loaded); }), notebookCall<VersionList>(`${pagePath}/history`)])
      .then(([, versions]) => {
        if (!active) return;
        setHistory(versions);
        setFailed('');
      })
      .catch((caught) => {
        if (!active) return;
        setHistory(undefined);
        setFailed(messageOf(caught));
      });
    return () => { active = false; };
  }, [pagePath, revision]);
  const { list, sizes } = useLineCounts(pagePath, history);
  useAnnounce(failed, 'assertive');
  useAnnounce(!failed && !history && 'Loading history', 'polite', 1000);
  const pageTitle = page?.page.title || pageTitles.get(pagePath) || '';
  return (
    <Page id="history" className="notebook-page history-page" title="History" subtitle={pageTitle || (failed ? file : '\u00a0')}
      back={<IconLink icon="back" label="Back to page" href={pageHref(name, file)} />}
      tools={<IconButton icon="refresh" label="Reload History" onClick={refresh} />}
      messages={<>
        {failed && <p data-message="error" className="notebook-error">{failed}</p>}
        {!failed && !history && <p className="muted" data-message="note">Loading history…</p>}
      </>}>
      {history && history.versions.length === 0 && <QuietEmpty icon="history">No earlier versions yet.</QuietEmpty>}
      {history && history.versions.length > 0 && (
        <ol ref={list} className="history-list" aria-label="Versions">
          {history.versions.map((version, index) => {
            const day = dayText(version.time), title = changeTitle(version, pageTitle);
            return <li key={version.id} data-index={index} className="history-item" title={makerWords(version.who, version.makers).join(' ')}>
              {day && (index === 0 || day !== dayText(history.versions[index - 1].time)) && <h2 className="history-day">{day}</h2>}
              <div className="history-row" data-current={index === 0 || undefined}>
                {index === 0 && <span className="sr-only">Current version</span>}
                <Makers who={version.who} makers={version.makers} most={3}/>
                <a className="history-version" href={versionHref(name, file, version.id)}>
                  <span className={title ? undefined : 'sr-only'}>{version.description || 'Changed this page'}</span>
                </a>
                <div className="history-meta">
                  {(!history.truncated || index < history.versions.length - 1) && <Size counts={sizes[version.id]} />}
                  {day && <time dateTime={version.time}>{clockText(version.time)}</time>}
                </div>
              </div>
            </li>;
          })}
        </ol>
      )}
      {history?.truncated && <p className="muted">Only the newest 50 versions are listed. Older versions are not shown here.</p>}
    </Page>
  );
}

// Unchanged is a fold in the text. Its accessible name adds the first hidden words, so several folds can be told apart.
// Opening it moves focus to the text that takes the button's place.
function Unchanged({ blocks }: { blocks: string[] }) {
  const [open, setOpen] = useState(false);
  const text = useRef<HTMLDivElement>(null);
  useEffect(() => { if (open) text.current?.focus({ preventScroll: true }); }, [open]);
  if (open) return <div ref={text} className="markdown unchanged-text" role="group" aria-label="Unchanged text" tabIndex={-1}>
    {blocks.map((block, i) => <SameBlock key={i} text={block} shift={1} />)}
  </div>;
  const words: string[] = [];
  for (const block of blocks) {
    for (const [word] of block.matchAll(/[\p{L}\p{M}\p{N}]+/gu)) {
      words.push(word);
      if (words.length === 6) break;
    }
    if (words.length === 6) break;
  }
  const start = words.join(' ');
  const what = !blocks.every(isParagraph) ? 'unchanged text' : blocks.length === 1 ? '1 unchanged paragraph' : `${blocks.length} unchanged paragraphs`;
  return <button type="button" className="unchanged-fold" onClick={() => setOpen(true)}>
    Show {what}{start && <span className="sr-only">starting with {start}</span>}
  </button>;
}

// comparedWith names the version the changes are counted from, for screen readers.
const comparedWith = (earlier: VersionRead) => 'Compared with ' + whenText(earlier.version.time);

// ChangesText shows what this version changed since the one before it.
function ChangesText({ earlier, changes }: { earlier: VersionRead; changes: Change[] }) {
  return <>
    <p className="muted">Since <time dateTime={earlier.version.time}>{whenText(earlier.version.time)}</time></p>
    {changes.length === 0 ? <p>{sameText}</p> : <div className="markdown page-changes">
      {changes.map((change, i) => {
        switch (change.kind) {
          case 'hidden': return <Unchanged key={i} blocks={change.blocks} />;
          default: return <PageChange key={i} change={change} shift={1} />;
        }
      })}
    </div>}
  </>;
}

// OldVersion shows one saved version of a page, read-only, as its changes or as the whole page. The newest version is
// the current page, so it has no Restore. Restore asks first, then saves this version as the person's new save. The
// base hash is the page's hash as it was when this screen opened, so a page changed since is refused and nothing is
// written.
export function OldVersion({ csrf, name, file, version }: { csrf: string; name: string; file: string; version: string }) {
  const [page, setPage] = useState<PageRead>();
  const [old, setOld] = useState<VersionRead>();
  // listed is this version in the version list, for its time and names when its text cannot be read.
  const [listed, setListed] = useState<Version>();
  // newest is unknown until the version list is read. previous is the version before this one, or why there is none.
  const [newest, setNewest] = useState<boolean>();
  const [previous, setPrevious] = useState<VersionRead | string>();
  const [whole, setWhole] = useState(false);
  const [failed, setFailed] = useState('');
  const [confirming, setConfirming] = useState(false);
  const [cancelled, setCancelled] = useState(false);
  const [restoring, setRestoring] = useState(false);
  const [restoreError, setRestoreError] = useState('');
  const [stale, setStale] = useState(false);
  const [attempt, setAttempt] = useState(0);
  const pagePath = `/${encodeURIComponent(name)}/pages/${encodeURIComponent(file)}`;
  const versionPath = `${pagePath}/history/${encodeURIComponent(version)}`;
  useEffect(() => {
    let active = true;
    async function readPrevious(): Promise<VersionRead | string> {
      try {
        const { versions, truncated } = await notebookCall<VersionList>(`${pagePath}/history`);
        const index = versions.findIndex((entry) => entry.id === version);
        if (active) {
          setNewest(index === 0);
          setListed(versions[index]);
        }
        if (index < 0) return notListed;
        const before = versions[index + 1];
        if (!before) return truncated ? notListed : '';
        return await notebookCall<VersionRead>(`${pagePath}/history/${encodeURIComponent(before.id)}`);
      } catch {
        if (active) setNewest((known) => known ?? false);
        return notRead;
      }
    }
    void readPrevious().then((result) => { if (active) setPrevious(result); });
    Promise.all([readPage(pagePath, (loaded) => { if (active) setPage(loaded); }), notebookCall<VersionRead>(versionPath)])
      .then(([, read]) => {
        if (!active) return;
        setOld(read);
        setFailed('');
      })
      .catch((caught) => { if (active) setFailed(messageOf(caught)); });
    return () => { active = false; };
  }, [pagePath, versionPath, version, attempt]);

  // Try again takes its button away, so focus waits on the messages. Then it goes to the button again, or to the text.
  const status = useRef<HTMLDivElement>(null);
  const article = useRef<HTMLElement>(null);
  function tryAgain() {
    status.current?.focus();
    setFailed('');
    setOld(undefined);
    setPrevious(undefined);
    setAttempt((value) => value + 1);
  }

  // The confirmation closes when a restore fails, so focus goes to the reason, or to the button that helps.
  const problem = useRef<HTMLParagraphElement>(null);
  useEffect(() => {
    if (restoreError) (problem.current?.querySelector('button') ?? problem.current)?.focus();
  }, [restoreError]);

  async function restore() {
    if (!page) return;
    setRestoring(true);
    setRestoreError('');
    setStale(false);
    try {
      await notebookCall(`${versionPath}/restore`, 'POST', csrf, { base_hash: page.page.hash });
      carryNotice(restoredNotice);
      window.location.hash = pageHref(name, file);
    } catch (caught) {
      const isStale = caught instanceof NotebookError && caught.code === 'page_changed';
      setStale(isStale);
      setRestoreError(isStale ? staleRestoreMessage : messageOf(caught));
      setConfirming(false);
    } finally {
      setRestoring(false);
    }
  }

  const shown = !failed && page && old && newest !== undefined ? { page, old } : undefined;
  const earlier = shown && typeof previous === 'object' ? previous : undefined;
  const changes = useMemo(() => earlier && old && pageChanges(earlier.content, old.content), [earlier, old]);
  const comparing = !whole && earlier && changes ? { earlier, changes } : undefined;
  const note = !shown ? '' : typeof previous === 'string' ? previous : earlier && !changes ? tooLong : '';
  const loading = failed ? '' : !shown ? 'Loading version' : previous === undefined ? 'Loading changes' : '';
  useEffect(() => {
    if (document.activeElement !== status.current) return;
    if (failed) status.current?.querySelector('button')?.focus();
    else if (!loading) article.current?.focus({ preventScroll: true });
  }, [failed, loading]);
  useAnnounce(failed, 'assertive');
  useAnnounce(loading, 'polite', 1000);
  useAnnounce(restoreError, 'assertive');
  useAnnounce(note, 'assertive');
  useAnnounce(comparing && (comparing.changes.length ? comparedWith(comparing.earlier) : sameText));
  const info = old?.version ?? listed;
  const when = info && whenText(info.time) && <time dateTime={info.time}>{whenText(info.time)}</time>;
  return (
    <Page id="old-version" className="notebook-page old-version" title={!info || newest === undefined ? 'Version' : newest ? 'Current version' : when ? <>Version from {when}</> : 'Version'}
      back={<IconLink icon="back" label="Back to History" href={historyHref(name, file)} />}
      subtitle={<span className="version-facts">
        <span>{page?.page.title || pageTitles.get(pagePath) || (failed ? file : '\u00a0')}</span>
        {newest && when && <span>{when}</span>}
        {info && <Makers who={info.who} makers={info.makers}/>}
      </span>}
      tools={shown && <>
        {earlier && changes && <div className="board-scope" role="group" aria-label="Version view">
          <button type="button" aria-pressed={!whole} onClick={() => setWhole(false)}>Changes</button>
          <button type="button" aria-pressed={whole} onClick={() => setWhole(true)}>Whole page</button>
        </div>}
        {!newest && !confirming && !stale && <button type="button" autoFocus={cancelled} onClick={() => setConfirming(true)}>Restore</button>}
      </>}
      messages={<>
        <div ref={status} className="version-status" tabIndex={-1}>
          {failed ? <ListError message={failed} retry={tryAgain} /> : loading && <p className="muted" data-message="note">{loading}…</p>}
        </div>
        {restoreError && <p ref={problem} tabIndex={-1} data-message="error" className={stale ? undefined : 'notebook-error'}>
          <span>{restoreError}</span>
          {stale && <button type="button" onClick={() => { window.location.hash = historyHref(name, file); }}>Reload History</button>}
        </p>}
        {note && <p className="muted" data-message="note">{note}</p>}
      </>}>
      {shown && confirming && (
        <section className="restore-confirm" aria-label="Confirm restore">
          <h2>Restore this version?</h2>
          <p>The page will show this old version. The newer text stays in the page's History, so you can get it back.</p>
          <div className="actions">
            <button type="button" onClick={() => void restore()} disabled={restoring}>{restoring ? 'Restoring…' : 'Restore'}</button>
            <button type="button" className="secondary" autoFocus onClick={() => { setCancelled(true); setConfirming(false); }} disabled={restoring}>Cancel</button>
          </div>
        </section>
      )}
      {shown && previous !== undefined && (
        <article ref={article} tabIndex={-1} className="page-body" aria-label={comparing ? 'Page changes' : newest ? 'Current version text' : 'Old version text'}>
          <PageBoundary>
            <LoadedPageLinks name={name} text={shown.old.content}>
              {comparing ? <ChangesText {...comparing} /> : <Markdown source={pageBody(shown.old.content)} shift={1} skipTitle={shown.page.page.title} />}
            </LoadedPageLinks>
          </PageBoundary>
        </article>
      )}
    </Page>
  );
}

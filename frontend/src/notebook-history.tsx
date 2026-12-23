import { Fragment, useEffect, useRef, useState, type ReactNode } from 'react';
import { IconLink } from './icons';
import { headingTag, Markdown, markdownBlocks, MarkdownTable, renderInline } from './markdown';
import { LoadedPageLinks } from './page-links';
import { useAnnounce } from './announcer';
import { isParagraph, listLine, pageChanges, type Piece, type TableChange } from './page-changes';
import { Page } from './page';
import { messageOf, notebookCall, NotebookError, type PageRead, type VersionList, type Version, type VersionRead } from './notebook-api';
import { historyHref, pageHref, versionHref } from './notebook-links';
import { carryNotice, PageBoundary } from './notebook-page';

// A page's History: the list of its saved versions, and one version, read-only. An old version can be restored.

const staleRestoreMessage = 'This page changed since you opened its History. Reload the History to see the newest versions, then restore again.';
const restoredNotice = 'Restored. The page shows the earlier version now, and the newer text is still in its History.';

// whenText shows a version time to the minute, such as "Dec 10, 9:00 AM", with the year when it is not this year.
function whenText(value: string): string {
  const time = new Date(value);
  if (Number.isNaN(time.getTime())) return '';
  const year = time.getFullYear() === new Date().getFullYear() ? undefined : 'numeric';
  return time.toLocaleString(undefined, { year, month: 'short', day: 'numeric', hour: 'numeric', minute: '2-digit' });
}

function byline(name: string) {
  return name === 'Before names were recorded' ? name : 'Made by ' + name;
}

// fullByline names everyone who made a version, such as "Made by Mira, you and Claude Code (kept by Mira)". The server
// sends the names apart, with a semicolon between them.
function fullByline({ who, full_who }: Version) {
  const names = (full_who ? full_who.split('; ') : [who]).map((name) => name.replace(/, kept by (.+)$/, ' (kept by $1)'));
  const last = names.pop();
  return byline(names.length ? `${names.join(', ')} and ${last}` : last!);
}

// pageTitles keeps the titles these screens have read, so the next one can show a page's title while it loads or when it fails.
const pageTitles = new Map<string, string>();

// readPage reads the page these screens are about, and passes it on as soon as it arrives.
async function readPage(pagePath: string, show: (page: PageRead) => void) {
  const loaded = await notebookCall<PageRead>(pagePath);
  pageTitles.set(pagePath, loaded.page.title);
  show(loaded);
}

// PageHistory lists the saved versions of one page, newest first. Each version opens read-only.
export function PageHistory({ name, file }: { name: string; file: string }) {
  const [page, setPage] = useState<PageRead>();
  const [history, setHistory] = useState<VersionList>();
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
      .catch((caught) => { if (active) setFailed(messageOf(caught)); });
    return () => { active = false; };
  }, [pagePath]);
  useAnnounce(failed, 'assertive');
  useAnnounce(!failed && !history && 'Loading history', 'polite', 1000);
  return (
    <Page id="history" className="notebook-page history-page" title="History" subtitle={page?.page.title || pageTitles.get(pagePath) || (failed ? file : '\u00a0')}
      back={<IconLink icon="back" label="Back to page" href={pageHref(name, file)} />}
      messages={<>
        {failed && <p data-message="error" className="notebook-error">{failed}</p>}
        {!failed && !history && <p className="muted" data-message="note">Loading history…</p>}
      </>}>
      {history && history.versions.length === 0 && <p className="empty">No earlier versions yet.</p>}
      {history && history.versions.length > 0 && (
        <ol className="history-list" aria-label="Versions">
          {history.versions.map((version, index) => {
            const short = byline(version.who), full = fullByline(version);
            return <li key={version.id} className="history-item" title={full.replace(/^Made by /, '')}>
              <a className="history-version" href={versionHref(name, file, version.id)}>{version.description || 'Changed this page'}</a>
              <span className="history-meta">
                <time dateTime={version.time}>{whenText(version.time)}</time>
                <span className="history-who">
                  <span aria-hidden={short !== full}>{short}</span>
                  {short !== full && <span className="sr-only">{full}</span>}
                </span>
              </span>
              {index === 0 && <span className="history-current">Current</span>}
            </li>;
          })}
        </ol>
      )}
      {history?.truncated && <p className="muted">Only the newest 50 versions are listed. Older versions are not shown here.</p>}
    </Page>
  );
}

// ListItem is one list item on its own, with its own number and depth.
function ListItem({ mark, children }: { mark: string; children: ReactNode }) {
  const [, indent, sign] = /^([ \t]*)(\S+)/.exec(mark)!;
  const depth = Math.min(Math.floor(indent.replace(/\t/g, '    ').length / 2), 5);
  const style = depth ? { marginInlineStart: depth * 22 } : undefined;
  return /^\d/.test(sign) ? <ol start={parseInt(sign, 10)} style={style}><li>{children}</li></ol> : <ul style={style}><li>{children}</li></ul>;
}

// SameBlock is a block that did not change, drawn as the page draws it.
function SameBlock({ text }: { text: string }) {
  const mark = listLine.exec(text)?.[0];
  if (mark) return <ListItem mark={mark}>{renderInline(text.slice(mark.length).trim(), 'item')}</ListItem>;
  return <>{markdownBlocks(text, 1)}</>;
}

// Unchanged is a fold in the text. Its accessible name adds the first hidden words, so several folds can be told apart.
// Opening it moves focus to the text that takes the button's place.
function Unchanged({ blocks }: { blocks: string[] }) {
  const [open, setOpen] = useState(false);
  const text = useRef<HTMLDivElement>(null);
  useEffect(() => { if (open) text.current?.focus({ preventScroll: true }); }, [open]);
  if (open) return <div ref={text} className="markdown unchanged-text" role="group" aria-label="Unchanged text" tabIndex={-1}>
    {blocks.map((block, i) => <SameBlock key={i} text={block} />)}
  </div>;
  const start = blocks.join(' ').match(/[\p{L}\p{M}\p{N}]+/gu)?.slice(0, 6).join(' ');
  const what = !blocks.every(isParagraph) ? 'unchanged text' : blocks.length === 1 ? '1 unchanged paragraph' : `${blocks.length} unchanged paragraphs`;
  return <button type="button" className="unchanged-fold" onClick={() => setOpen(true)}>
    Show {what}{start && <span className="sr-only">starting with {start}</span>}
  </button>;
}

// Marks draws added and removed text as tracked changes. The space around a mark stays plain.
function Marks({ pieces }: { pieces: Piece[] }) {
  return <>{pieces.map(({ kind, text }, i) => {
    if (kind === 'same') return text;
    const Tag = kind === 'added' ? 'ins' : 'del';
    const words = text.trim() || text;
    const at = text.indexOf(words);
    const before = i > 0 && pieces[i - 1].kind === 'removed' ? pieces[i - 1].text : '';
    const apart = kind === 'added' && !!before && !/\s$/.test(before) && !/^\s/.test(text);
    return <Fragment key={i}>
      {text.slice(0, at)}
      <Tag className={apart ? 'apart' : undefined}><span className="sr-only">{kind === 'added' ? 'Added: ' : 'Removed: '}</span>{words}</Tag>
      {text.slice(at + words.length)}
    </Fragment>;
  })}</>;
}

function EditedBlock({ pieces }: { pieces: Piece[] }) {
  // Only one line can be a heading or a list item. A very large page comes as one text of many lines, which stays as it is.
  const [first, ...rest] = pieces;
  const line = (rest.length === 0 || first.kind === 'same') && !first.text.includes('\n') ? first.text : '';
  const heading = /^[ \t]{0,3}(#{1,6})[ \t]+/.exec(line);
  const mark = heading?.[0] ?? listLine.exec(line)?.[0];
  if (!mark) return <p className="edited-text"><Marks pieces={pieces} /></p>;
  const content = <Marks pieces={[{ ...first, text: line.slice(mark.length) }, ...rest]} />;
  if (!heading) return <ListItem mark={mark}>{content}</ListItem>;
  const Tag = headingTag(heading[1].length, 1);
  return <Tag>{content}</Tag>;
}

// ChangedTable is one table with its changed rows and cells marked. A table that came or went is marked throughout.
function ChangedTable({ align, rows }: TableChange) {
  const [header, ...body] = rows;
  const label = header.kind === 'added' ? 'Added table' : header.kind === 'removed' ? 'Removed table' : 'Changed table';
  const cell = (pieces: Piece[], key: string) => pieces.length === 1 && pieces[0].kind === 'same' ? renderInline(pieces[0].text, key) : <Marks pieces={pieces} />;
  return <MarkdownTable label={label}>
    <table>
      <thead><tr>{header.cells.map((pieces, column) => <th key={column} scope="col" style={{ textAlign: align[column] }}>{cell(pieces, `h${column}`)}</th>)}</tr></thead>
      <tbody>{body.map((row, i) => (
        <tr key={i} className={row.kind === 'added' ? 'is-added' : undefined}>{row.cells.map((pieces, column) => <td key={column} style={{ textAlign: align[column] }}>{cell(pieces, `${i}-${column}`)}</td>)}</tr>
      ))}</tbody>
    </table>
  </MarkdownTable>;
}

// ChangesText shows what this version changed since the one before it.
function ChangesText({ earlier, old }: { earlier: VersionRead; old: VersionRead }) {
  return <>
    <p className="muted">Changes since the previous version, saved <time dateTime={earlier.version.time}>{whenText(earlier.version.time)}</time>.</p>
    {earlier.content === old.content ? <p>Both versions have the same text.</p> : <div className="markdown page-changes">
      {pageChanges(earlier.content, old.content).map((change, i) => {
        switch (change.kind) {
          case 'spacing': return <p key={i} className="muted">{change.alone ? 'Only spacing or line breaks changed.' : 'Spacing or line breaks also changed.'}</p>;
          case 'edit': return <EditedBlock key={i} pieces={change.pieces} />;
          case 'table': return <ChangedTable key={i} {...change} />;
          case 'hidden': return <Unchanged key={i} blocks={change.blocks} />;
          case 'context': return <SameBlock key={i} text={change.text} />;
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
        if (index < 0) return 'The previous version is not listed.';
        const before = versions[index + 1];
        if (!before) return truncated ? 'The previous version is not listed.' : '';
        return await notebookCall<VersionRead>(`${pagePath}/history/${encodeURIComponent(before.id)}`);
      } catch {
        if (active) setNewest((known) => known ?? false);
        return 'Factory could not read the previous version.';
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
  }, [pagePath, versionPath, version]);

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
  const comparing = earlier && !whole ? earlier : undefined;
  const note = shown && typeof previous === 'string' ? previous : '';
  const loading = failed ? '' : !shown ? 'Loading version' : previous === undefined ? 'Loading changes' : '';
  useAnnounce(failed, 'assertive');
  useAnnounce(loading, 'polite', 1000);
  useAnnounce(restoreError, 'assertive');
  useAnnounce(note, 'assertive');
  useAnnounce(comparing && (comparing.content === old?.content ? 'Both versions have the same text.' : `Changes since the previous version, saved ${whenText(comparing.version.time)}.`));
  const info = old?.version ?? listed;
  const status = newest ? 'Current version' : 'Old version';
  return (
    <Page id="old-version" className="notebook-page old-version" title={info && whenText(info.time) ? <time dateTime={info.time}>{whenText(info.time)}</time> : 'Version'}
      back={<IconLink icon="back" label="Back to History" href={historyHref(name, file)} />}
      subtitle={<>
        {info && newest !== undefined && <span>{status}</span>}
        <span>{page?.page.title || pageTitles.get(pagePath) || (failed ? file : '\u00a0')}</span>
        {info && <span>{fullByline(info)}</span>}
      </>}
      tools={shown && <>
        {earlier && <div className="board-scope" role="group" aria-label="Version view">
          <button type="button" aria-pressed={!whole} onClick={() => setWhole(false)}>Changes</button>
          <button type="button" aria-pressed={whole} onClick={() => setWhole(true)}>Whole page</button>
        </div>}
        {!newest && !confirming && !stale && <button type="button" autoFocus={cancelled} onClick={() => setConfirming(true)}>Restore</button>}
      </>}
      messages={<>
        {failed && <p data-message="error" className="notebook-error">{failed}</p>}
        {restoreError && <p ref={problem} tabIndex={-1} data-message="error" className={stale ? undefined : 'notebook-error'}>
          <span>{restoreError}</span>
          {stale && <button type="button" onClick={() => { window.location.hash = historyHref(name, file); }}>Reload History</button>}
        </p>}
        {loading && <p className="muted" data-message="note">{loading}…</p>}
        {note && <p className="muted" data-message="note">{note}</p>}
      </>}>
      {shown && confirming && (
        <section className="restore-confirm" aria-label="Confirm restore">
          <h2>Restore this version?</h2>
          <p>The page will show this old version. The newer text stays in the page's History, so you can get it back.</p>
          <div className="actions">
            <button type="button" onClick={() => void restore()} disabled={restoring}>{restoring ? 'Restoring…' : 'Yes, restore this version'}</button>
            <button type="button" className="secondary" autoFocus onClick={() => { setCancelled(true); setConfirming(false); }} disabled={restoring}>Cancel</button>
          </div>
        </section>
      )}
      {shown && previous !== undefined && (
        <article className="page-body" aria-label={comparing ? 'Page changes' : `${status} text`}>
          <PageBoundary>
            {comparing ? <ChangesText earlier={comparing} old={shown.old} />
              : <LoadedPageLinks name={name} text={shown.old.content}><Markdown source={shown.old.content} shift={1} skipTitle={shown.page.page.title} /></LoadedPageLinks>}
          </PageBoundary>
        </article>
      )}
    </Page>
  );
}

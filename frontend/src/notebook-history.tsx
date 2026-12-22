import { useEffect, useState } from 'react';
import { IconLink } from './icons';
import { Markdown } from './markdown';
import { LoadedPageLinks } from './page-links';
import { announce, useAnnounce } from './announcer';
import { pageChanges, type Piece } from './page-changes';
import { Page } from './page';
import { messageOf, notebookCall, NotebookError, type PageRead, type VersionList, type VersionRead } from './notebook-api';
import { historyHref, pageHref, versionHref } from './notebook-links';
import { carryNotice, PageBoundary } from './notebook-page';

// A page's History: the list of its saved versions, and one old version that can be restored.

const staleRestoreMessage = 'This page changed since you opened its History. Reload the History to see the newest versions, then restore again.';
const restoredNotice = 'Restored. The page shows the earlier version now, and the newer text is still in its History.';

// whenText shows a version time to the minute, such as "Dec 10, 2026, 9:00 AM".
function whenText(value: string): string {
  const time = new Date(value);
  return Number.isNaN(time.getTime()) ? '' : time.toLocaleString(undefined, { dateStyle: 'medium', timeStyle: 'short' });
}

function byline(name: string) {
  return name === 'Before names were recorded' ? name : 'Made by ' + name;
}

// PageHistory lists the saved versions of one page, newest first. Each version opens read-only.
export function PageHistory({ name, file }: { name: string; file: string }) {
  const [page, setPage] = useState<PageRead>();
  const [history, setHistory] = useState<VersionList>();
  const [failed, setFailed] = useState('');
  const pagePath = `/${encodeURIComponent(name)}/pages/${encodeURIComponent(file)}`;
  useEffect(() => {
    let active = true;
    Promise.all([notebookCall<PageRead>(pagePath), notebookCall<VersionList>(`${pagePath}/history`)])
      .then(([loaded, versions]) => {
        if (!active) return;
        setPage(loaded);
        setHistory(versions);
        setFailed('');
      })
      .catch((caught) => { if (active) setFailed(messageOf(caught)); });
    return () => { active = false; };
  }, [pagePath]);
  useAnnounce(failed, 'assertive');
  useAnnounce(!failed && !history && 'Loading history', 'polite', 1000);
  return (
    <Page id="history" className="notebook-page history-page" title="History" subtitle={page?.page.title || file}
      back={<IconLink icon="back" label="Back to page" href={pageHref(name, file)} />}
      messages={<>
        {failed && <p data-message="error" className="notebook-error">{failed}</p>}
        {!failed && !history && <p className="muted" data-message="note">Loading history…</p>}
      </>}>
      {history && history.versions.length === 0 && <p className="empty">No earlier versions yet.</p>}
      {history && history.versions.length > 0 && (
        <ol className="history-list" aria-label="Versions">
          {history.versions.map((version, index) => (
            <li key={version.id} className="history-item" title={version.full_who || version.who}>
              <a className="history-version" href={versionHref(name, file, version.id)}>{version.description || 'Changed this page'}</a>
              <span className="history-meta">
                <time dateTime={version.time}>{whenText(version.time)}</time>
                <span className="history-who">
                  <span aria-hidden={!!version.full_who}>{byline(version.who)}</span>
                  {version.full_who && <span className="sr-only">{byline(version.full_who)}</span>}
                </span>
              </span>
              {index === 0 && <span className="history-current">Current</span>}
            </li>
          ))}
        </ol>
      )}
      {history?.truncated && <p className="muted">Only the newest 50 versions are listed. Older versions are not shown here.</p>}
    </Page>
  );
}

async function earlierVersion(path: string, version: string): Promise<VersionRead | string> {
  try {
    const { versions, truncated } = await notebookCall<VersionList>(path);
    const index = versions.findIndex(entry => entry.id === version);
    if (index < 0) return 'The previous version is not listed.';
    const previous = versions[index + 1];
    if (!previous) return truncated ? 'The previous version is not listed.' : '';
    return await notebookCall<VersionRead>(`${path}/${encodeURIComponent(previous.id)}`);
  } catch {
    return 'Factory could not read the previous version.';
  }
}

function Unchanged({ text }: { text: string }) {
  const [open, setOpen] = useState(false);
  if (open) return <Markdown source={text} shift={1} />;
  return <button type="button" className="secondary" onClick={() => { setOpen(true); announce('Showing unchanged text.'); }}>Show unchanged text</button>;
}

function EditedBlock({ pieces }: { pieces: Piece[] }) {
  const first = pieces[0];
  const marker = first.kind === 'same' || pieces.length === 1 ? /^(#{1,6}|[-*+]|\d{1,9}[.)]) /.exec(first.text) : null;
  const content = pieces.map(({ kind, text }, i) => {
    const value = i === 0 && marker ? text.slice(marker[0].length) : text;
    if (kind === 'same') return value;
    const Tag = kind === 'added' ? 'ins' : 'del';
    return <Tag key={i} className={kind === 'added' ? 'diff-added' : 'diff-deleted'}><span className="sr-only">{kind === 'added' ? 'Added: ' : 'Removed: '}</span>{value}</Tag>;
  });
  if (!marker) return <p>{content}</p>;
  if (marker[1] === '#') return <h2>{content}</h2>;
  if (marker[1].startsWith('#')) return <h3>{content}</h3>;
  if (/^\d/.test(marker[1])) return <ol start={parseInt(marker[1], 10)}><li>{content}</li></ol>;
  return <ul><li>{content}</li></ul>;
}

function VersionText({ name, title, old, previous }: { name: string; title: string; old: VersionRead; previous?: VersionRead | string }) {
  const [whole, setWhole] = useState(false);
  const earlier = typeof previous === 'object' ? previous : undefined;
  const comparing = earlier && !whole;
  const same = comparing && earlier.content === old.content;
  const note = typeof previous === 'string' ? previous : '';
  useAnnounce(previous === undefined && 'Loading changes', 'polite', 1000);
  useAnnounce(note, 'assertive');
  useAnnounce(same ? 'Both versions have the same text.' : comparing && `Changes since the previous version, saved ${whenText(earlier.version.time)}.`);
  if (previous === undefined) return <p className="muted" data-message="note">Loading changes…</p>;
  return <>
    {earlier && <div><div className="board-scope" role="group" aria-label="Version view">
      <button type="button" aria-pressed={!whole} onClick={() => setWhole(false)}>Changes</button>
      <button type="button" aria-pressed={whole} onClick={() => setWhole(true)}>Whole page</button>
    </div></div>}
    {note && <p className="muted" data-message="note">{note}</p>}
    <article className="page-body old-version-text" aria-label={comparing ? 'Page changes' : 'Old version text'}>
      <PageBoundary>
        {comparing ? <>
          <p className="muted">Changes since the previous version, saved <time dateTime={earlier.version.time}>{whenText(earlier.version.time)}</time>.</p>
          {same ? <p>Both versions have the same text.</p> : <div className="markdown page-changes">
            {pageChanges(earlier.content, old.content).map((change, i) => {
              if (change.kind === 'edit') return <EditedBlock key={i} pieces={change.pieces} />;
              if (change.kind === 'hidden') return <Unchanged key={i} text={change.text} />;
              return <Markdown key={i} source={change.text} shift={1} />;
            })}
          </div>}
        </> : <LoadedPageLinks name={name} text={old.content}><Markdown source={old.content} shift={1} skipTitle={title} /></LoadedPageLinks>}
      </PageBoundary>
    </article>
  </>;
}

// OldVersion shows one saved version of a page, read-only. Restore asks first, then saves this version as the
// person's new save. The base hash is the page's hash as it was when this screen opened, so a page changed since
// is refused and nothing is written.
export function OldVersion({ csrf, name, file, version }: { csrf: string; name: string; file: string; version: string }) {
  const [page, setPage] = useState<PageRead>();
  const [old, setOld] = useState<VersionRead>();
  const [previous, setPrevious] = useState<VersionRead | string>();
  const [failed, setFailed] = useState('');
  const [confirming, setConfirming] = useState(false);
  const [restoring, setRestoring] = useState(false);
  const [restoreError, setRestoreError] = useState('');
  const [stale, setStale] = useState(false);
  const pagePath = `/${encodeURIComponent(name)}/pages/${encodeURIComponent(file)}`;
  const versionPath = `${pagePath}/history/${encodeURIComponent(version)}`;
  useEffect(() => {
    let active = true;
    void earlierVersion(`${pagePath}/history`, version).then(result => { if (active) setPrevious(result); });
    Promise.all([notebookCall<PageRead>(pagePath), notebookCall<VersionRead>(versionPath)])
      .then(([loaded, read]) => {
        if (!active) return;
        setPage(loaded);
        setOld(read);
        setFailed('');
      })
      .catch((caught) => { if (active) setFailed(messageOf(caught)); });
    return () => { active = false; };
  }, [pagePath, versionPath, version]);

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

  useAnnounce(failed, 'assertive');
  useAnnounce(!failed && (!page || !old) && 'Loading old version', 'polite', 1000);
  useAnnounce(restoreError, 'assertive');
  if (failed) {
    return (
      <section className="notebook-page" aria-labelledby="old-version-title">
        <p><IconLink icon="back" label="Back to History" href={historyHref(name, file)} /></p>
        <h1 id="old-version-title">Old version</h1>
        <p data-message="error" className="notebook-error">{failed}</p>
      </section>
    );
  }
  if (!page || !old) return <p className="muted" data-message="note">Loading old version…</p>;
  return (
    <section className="notebook-page page-view old-version" aria-labelledby="old-version-title">
      <p><IconLink icon="back" label="Back to History" href={historyHref(name, file)} /></p>
      <h1 id="old-version-title">Old version</h1>
      <section className="old-version-note" aria-label="Old version notice">
        <p><strong>Old version.</strong> This is not the current page. It is read only. Saved {whenText(old.version.time)}. {byline(old.version.full_who || old.version.who)}.</p>
      </section>
      {restoreError && <p data-message="error" className="notebook-error">{restoreError}</p>}
      {stale && (
        <div className="actions">
          <button type="button" onClick={() => { window.location.hash = historyHref(name, file); }}>Reload History</button>
        </div>
      )}
      {!confirming && !stale && <div className="actions"><button type="button" onClick={() => setConfirming(true)} disabled={restoring}>Restore this version</button></div>}
      {confirming && (
        <section className="restore-confirm" aria-label="Confirm restore">
          <h2>Restore this version?</h2>
          <p>The page will show this old version. The newer text stays in the page's History, so you can get it back.</p>
          <div className="actions">
            <button type="button" onClick={() => void restore()} disabled={restoring}>{restoring ? 'Restoring…' : 'Yes, restore this version'}</button>
            <button type="button" className="secondary" onClick={() => setConfirming(false)} disabled={restoring}>Cancel</button>
          </div>
        </section>
      )}
      <VersionText name={name} title={page.page.title} old={old} previous={previous} />
    </section>
  );
}

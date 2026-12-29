import { Icon, IconButton, IconLink } from './icons';
import { useEffect, useState } from 'react';
import type { FormEvent, ReactNode } from 'react';
import { useAnnounce } from './announcer';
import { ListError, LoadingRows, Page } from './page';
import { decodePart, downloadFailure, messageOf, notebookCall, NotebookError, notebookZip, saveFile, type NotebookSummary, type PageList } from './notebook-api';
import { pageHref } from './notebook-links';
import { pageFileName } from './page-names';
import { PageTypeButton, PageTypeFilter, PageTypeMark } from './page-type-mark';
import { typeHead, typeOf, type PageType } from './page-types';
import { handService, type HandSetup } from './notebook-hand';
import { NotebookPage, PageBoundary } from './notebook-page';
import { OldVersion, PageHistory } from './notebook-history';
import { ResultScreen } from './notebook-review';
import { Updated } from './updated';
import { follow, noteNews, orderedReads } from './asset-news';

// notebookPrivacyWords says where a notebook's text goes. It holds on every setup: pages are files in the projects
// folder, and a hand-off sends the request and the notebook text to the AI service the operator chose, which everyone can see under Users.
const notebookPrivacyWords = (service?: string) => `Pages are plain files on your Factory server. Work you give an agent, and the text of your notes, go to ${service || 'the AI service listed under Users'}.`;

export const notebookTemplates = [
  { id: 'blank', label: 'Blank' },
  { id: 'house-renovation', label: 'House renovation' },
  { id: 'property-purchase', label: 'Property purchase' },
  { id: 'product-research', label: 'Product research' },
  { id: 'compare-options', label: 'Compare options' },
  { id: 'diary', label: 'Diary' },
];

const loadFailure = "Factory couldn't load the pages.";

// notebookRoute reads #notebook/<name>, #notebook/<name>/<page file>, the page's History at
// .../history, one old version at .../history/<version>, and an agent's result at
// #notebook/<name>/result/<job id>. A page file always ends in .md, so "result" is never a page.
export function notebookRoute(hash: string): { name: string; file: string; history: boolean; version: string; result: string } {
  const [name = '', file = '', section = '', version = ''] = hash.replace(/^#notebook\//, '').split('/').map(decodePart);
  if (file === 'result') return { name, file: '', history: false, version: '', result: section };
  return { name, file, history: section === 'history', version, result: '' };
}

// NotebookScreen chooses the notebook screen for the address.
export function NotebookScreen({ csrf, hash, setup }: { csrf: string; hash: string; setup: HandSetup }) {
  const { name, file, history, version, result } = notebookRoute(hash);
  if (name && result) {
    return <PageBoundary key={hash}><ResultScreen key={`${name}/${result}`} csrf={csrf} name={name} jobID={result} /></PageBoundary>;
  }
  return (
    <PageBoundary key={hash}>
      {name && file && history && version && <OldVersion key={`${name}/${file}/${version}`} csrf={csrf} name={name} file={file} version={version} />}
      {name && file && history && !version && <PageHistory key={`${name}/${file}/history`} name={name} file={file} />}
      {name && file && !history && <NotebookPage key={`${name}/${file}`} csrf={csrf} name={name} file={file} setup={setup} />}
      {name && !file && <NotebookPages key={name} csrf={csrf} name={name} serviceLabel={handService(setup.agents)} />}
    </PageBoundary>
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
      <button type="submit" aria-busy={busy || undefined} disabled={busy || !words || !name}>{busy ? 'Creating…' : 'Create'}</button>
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
    const start = orderedReads();
    const load = async () => {
      const current = start(name);
      try {
        const pages = await notebookCall<PageList>(`/${encodeURIComponent(name)}/pages`);
        if (active && current()) { setList(pages); setFailed(''); }
      } catch (caught) {
        if (active && current()) {
          if (caught instanceof NotebookError && caught.code === 'not_found') setList(undefined);
          setFailed(caught instanceof NotebookError && caught.message ? caught.message : loadFailure);
        }
      }
    };
    void notebookCall<{ notebooks: NotebookSummary[] }>('').then(({ notebooks }) => {
      if (active) setTitle(notebooks.find(notebook => notebook.name === name)?.title || name);
    }).catch(() => { if (active) setTitle(name); });
    void load();
    const stop = follow(noteNews, async names => { if (!names || names.includes(name)) await load(); });
    return () => { active = false; stop(); };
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
      back={<IconLink icon="back" label="Back to assets" href="#everything?kind=notebook" />}
      tools={<>
        {list && list.pages.length > 0 && !creating && <IconButton icon="plus" label="New page" autoFocus={creating === false} onClick={() => setCreating(true)} />}
        <IconLink icon="info" label={notebookPrivacyWords(serviceLabel)} href="#users" />
        {list && list.pages.length > 0 && <IconButton icon="download" label={downloading ? 'Preparing the zip…' : 'Download all notes (.zip)'} disabled={downloading} onClick={() => void downloadNotebook()} />}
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
              <Updated time={page.updated_at}/>
            </li>
          ))}
        </ul>
      )}
      {list?.truncated && <p className="muted">These notes have more pages than are listed here.</p>}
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
